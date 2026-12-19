package wa

// Ligar daqui. Como no atendimento (answer.go), o microfone só abre quando a
// outra pessoa atende, e a ligação tem a mesma regra de nunca ficar sem quem a
// desligue.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/voice"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller"
)

var (
	// callNoAnswerLimit: sem ninguém atender, a ligação é cancelada.
	callNoAnswerLimit = 60 * time.Second
	// callDialTimeout fica abaixo do limite de um pedido da TUI (30 s).
	callDialTimeout = 25 * time.Second
)

var (
	errCallsOff   = errors.New("ligar está desligado: veja [calls] no config")
	errCallTarget = errors.New("só dá para ligar para uma pessoa")
	errCallSelf   = errors.New("não dá para ligar para o seu próprio número")
	errCallBlock  = errors.New("contato bloqueado: desbloqueie para ligar")
	errTheyCall   = errors.New("essa pessoa está ligando: atenda a chamada")
	errOffline    = errors.New("sem conexão com o WhatsApp")
)

// callTarget confere se dá para ligar para a conversa.
func (d *Daemon) callTarget(chat string) (types.JID, error) {
	jid, err := types.ParseJID(chat)
	if err != nil || jid.User == "" || jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer {
		return types.EmptyJID, errCallTarget
	}
	if me := d.cli.Store.ID; me != nil && jid.User == me.User || d.cli.Store.LID.User != "" && jid.User == d.cli.Store.LID.User {
		return types.EmptyJID, errCallSelf
	}
	if d.isBlocked(chat) {
		return types.EmptyJID, errCallBlock
	}
	return jid.ToNonAD(), nil
}

// startCall liga para a pessoa da conversa. conn é a TUI que pediu.
func (d *Daemon) startCall(conn uint64, chat string, video bool) error {
	if d.dialCall == nil {
		return errCallsOff
	}
	jid, err := d.callTarget(chat)
	if err != nil {
		return err
	}
	d.mu.Lock()
	online := d.status.State == "online"
	d.mu.Unlock()
	if !online {
		return errOffline
	}
	ctx, cancel := context.WithTimeout(context.Background(), callDialTimeout)
	defer cancel()
	name := d.contactName(ctx, jid, "")

	// Antes de sair pela rede, a ligação já ocupa o lugar: outra não começa
	// junto, e dá para cancelar. Até o WhatsApp dar um id, ela tem um
	// provisório.
	temp := "saindo-" + ipc.NewMsgID()
	s := &callSession{conn: conn, done: make(chan struct{})}
	lc := &liveCall{chat: chat, msgID: "call-" + temp, name: name, video: video, outgoing: true, offered: time.Now(), session: s}
	callsMu.Lock()
	switch _, theirs := ringingCall(chat, ""); {
	case inCall() != "":
		err = errBusyCall
	case theirs != nil:
		err = errTheyCall
	default:
		calls[temp] = lc
		d.broadcastCall(temp, lc, ipc.CallCalling, lc.offered)
	}
	callsMu.Unlock()
	if err != nil {
		return err
	}

	mic, spk, err := d.callAudio(func(note string) { d.callNote(s, note) })
	if err != nil {
		d.dropCall(temp, lc)
		return fmt.Errorf("não deu para abrir o áudio: %w", err)
	}
	if !s.attach(mic, spk) {
		return nil // cancelada enquanto o áudio abria
	}
	engine, id, err := d.dialCall(ctx, jid.String(), video)
	if err != nil {
		d.dropCall(temp, lc)
		return fmt.Errorf("não deu para ligar: %w", err)
	}
	// Sem o alto-falante até atenderem; o microfone, ainda fechado, dá silêncio.
	engine.Receive(voice.Discard{})
	engine.Play(mic)

	// A linha entra antes de a ligação poder acabar, para o fim achá-la.
	line := ipc.Message{ID: "call-" + id, Chat: chat, Sender: d.me(), FromMe: true,
		TS: lc.offered.UnixMilli(), Kind: "other", Text: callText(video, callOutRinging, 0)}
	if _, err := d.st.SaveMessage(line, nil, false, false); err != nil {
		d.log.Error("linha da chamada", "err", err)
	}
	d.srv.Broadcast(ipc.EvMessage, line)
	d.pushChat(chat)

	callsMu.Lock()
	cancelled := calls[temp] != lc
	if !cancelled {
		delete(calls, temp)
		d.broadcastCall(temp, lc, ipc.CallEnded, time.Now())
		lc.msgID, lc.engine = line.ID, engine
		calls[id] = lc
		d.broadcastCall(id, lc, ipc.CallCalling, lc.offered)
	}
	callsMu.Unlock()
	if cancelled {
		d.applyUpdate(chat, line.ID, "other", callText(video, callOutUnanswered, 0), false, true)
		if err := engine.Hangup(); err != nil {
			d.log.Warn("cancelando a ligação", "call", id, "err", err)
		}
		return nil
	}
	d.bindCallCallbacks(id, lc, s, engine)
	engine.OnEnd(func(reason string) { d.engineEnded(id, lc, reason) })
	// Em goroutine: o aviso vem do tratamento de eventos do WhatsApp.
	engine.OnPeerAccept(func() { go d.peerAnswered(id, lc, mic, spk) })
	if engine.State() == meowcaller.CallPhaseEnded {
		d.engineEnded(id, lc, "") // acabou antes de haver quem ouvisse
	}
	d.goSafe("chamada sem resposta", func() { d.watchNoAnswer(id, lc, s, callNoAnswerLimit) })
	return nil
}

// dropCall tira uma ligação que não chegou a sair.
func (d *Daemon) dropCall(id string, lc *liveCall) {
	callsMu.Lock()
	if calls[id] == lc {
		delete(calls, id)
		d.broadcastCall(id, lc, ipc.CallEnded, time.Now())
	}
	callsMu.Unlock()
	lc.session.release()
}

// peerAnswered: a outra pessoa atendeu. Só agora o microfone abre.
func (d *Daemon) peerAnswered(id string, lc *liveCall, mic callMic, spk callSpeaker) {
	callsMu.Lock()
	current := calls[id] == lc && lc.accepted.IsZero()
	if current {
		lc.accepted = time.Now()
	}
	engine := lc.engine
	s := lc.session
	isVideo := lc.video
	callsMu.Unlock()
	if !current {
		return
	}
	engine.Receive(spk)
	if err := mic.Start(); err != nil {
		d.log.Warn("abrindo o microfone", "call", id, "err", err)
		d.endCall(id, lc) // se já tinha acabado, não faz nada
		return
	}
	if isVideo {
		d.startCallVideoMedia(id, lc, s, engine)
	}
	callsMu.Lock()
	current = calls[id] == lc
	if current {
		d.broadcastCall(id, lc, ipc.CallAnswered, lc.accepted)
	}
	callsMu.Unlock()
	if current {
		d.applyUpdate(lc.chat, lc.msgID, "other", callText(isVideo, callOutDone, 0), false, true)
		d.goSafe("silêncio da chamada", func() { d.watchSilence(id, lc, s, spk, callSilenceCheck, callSilenceLimit) })
	}
}

// watchNoAnswer cancela a ligação que ninguém atendeu.
func (d *Daemon) watchNoAnswer(id string, lc *liveCall, s *callSession, limit time.Duration) {
	select {
	case <-s.done:
		return
	case <-time.After(limit):
	}
	callsMu.Lock()
	waiting := calls[id] == lc && lc.accepted.IsZero()
	callsMu.Unlock()
	if waiting {
		d.log.Info("ninguém atendeu; cancelando", "call", id)
		d.endCall(id, lc)
	}
}
