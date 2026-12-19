package wa

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Chamadas recebidas. O whatsmeow só tem a sinalização, não o áudio:
// atender fica para o celular, mas dá para recusar daqui e saber como a
// chamada acabou. Cada uma vira uma linha na conversa que muda de estado:
// tocando → atendida no celular (com a duração), recusada ou perdida.
//
// Os eventos de outros aparelhos não chegam numa ordem fixa. Atender no
// celular gera CallAccept e CallTerminate "accepted_elsewhere", um logo depois
// do outro, em qualquer ordem. E a recusa de um aparelho pode ser seguida,
// segundos depois, pelo atendimento em outro: por isso a recusada de fora fica
// guardada por um tempo (declined), para ser corrigida.
//
// As TUIs acompanham o estado ao vivo (OpCalls e EvCall). Cada mudança é
// enviada com callsMu travado, para os eventos saírem na ordem em que o
// estado mudou.

type liveCall struct {
	chat     string // conversa (JID normalizado)
	msgID    string // linha da chamada na conversa
	creator  types.JID
	name     string
	video    bool
	offered  time.Time   // quando começou a tocar
	expiry   *time.Timer // limite de toque (callRingLimit) ou de guarda (callHoldLimit)
	expired  bool        // passou do limite: não está mais tocando
	notif    uint32      // notificação "tocando" (0 = não mostrou)
	accepted time.Time   // atendida em algum aparelho
	declined bool        // recusada em outro aparelho: guardada para correção
	rejected bool        // recusada aqui: definitivo

	engine   callHandle   // a chamada na meowcaller; nil = não dá para atender aqui
	session  *callSession // ligação deste computador (atendida, sendo atendida ou feita)
	outgoing bool         // feita daqui: quem decide o andamento é a meowcaller
}

// ringing: a chamada está tocando e ainda dá para recusar.
func (lc *liveCall) ringing() bool {
	return !lc.outgoing && lc.accepted.IsZero() && !lc.rejected && !lc.declined && !lc.expired
}

// hereState é o estado de uma ligação deste computador e desde quando.
func (lc *liveCall) hereState() (string, time.Time) {
	if lc.accepted.IsZero() {
		return ipc.CallCalling, lc.offered
	}
	return ipc.CallAnswered, lc.accepted
}

// callRingLimit: depois disso a chamada não está mais tocando, mesmo que o fim
// não tenha chegado.
var callRingLimit = 2 * time.Minute

// callHoldLimit: por quanto tempo a chamada recusada em outro aparelho espera
// um atendimento que a corrija (visto no log: 16 s).
var callHoldLimit = 2 * time.Minute

// Motivos de CallTerminate que dizem o que outro aparelho seu fez.
const (
	reasonAcceptedElsewhere = "accepted_elsewhere"
	reasonRejectedElsewhere = "rejected_elsewhere"
)

var (
	callsMu sync.Mutex
	calls   = map[string]*liveCall{} // call-id → chamada tocando, em andamento ou guardada
)

// Estados da linha da chamada.
const (
	callRinging  = "ringing"
	callAnswered = "answered"
	callHere     = "here" // atendida neste computador
	// Feitas deste computador.
	callOutRinging    = "out_ringing"
	callOutDone       = "out_done"
	callOutUnanswered = "out_unanswered"
	callOutRejected   = "out_rejected"
	callRejected      = "rejected"
	callMissed        = "missed"
)

// callText é o texto da linha da chamada na conversa.
func callText(video bool, state string, dur time.Duration) string {
	icon, kind := "📞", "voz"
	if video {
		icon, kind = "📹", "vídeo"
	}
	switch state {
	case callOutRinging:
		return fmt.Sprintf("%s Chamada de %s feita · chamando", icon, kind)
	case callOutUnanswered:
		return fmt.Sprintf("%s Chamada de %s feita · não atendida", icon, kind)
	case callOutRejected:
		return fmt.Sprintf("%s Chamada de %s feita · recusada", icon, kind)
	case callOutDone:
		t := fmt.Sprintf("%s Chamada de %s feita", icon, kind)
		if s := int(dur.Round(time.Second).Seconds()); s > 0 {
			t += fmt.Sprintf(" · %d:%02d", s/60, s%60)
		}
		return t
	case callAnswered, callHere:
		where := "no celular"
		if state == callHere {
			where = "aqui"
		}
		t := fmt.Sprintf("%s Chamada de %s · atendida %s", icon, kind, where)
		if s := int(dur.Round(time.Second).Seconds()); s > 0 {
			t += fmt.Sprintf(" · %d:%02d", s/60, s%60)
		}
		return t
	case callRejected:
		return fmt.Sprintf("%s Chamada de %s recusada", icon, kind)
	case callMissed:
		return fmt.Sprintf("%s Chamada de %s perdida", icon, kind)
	}
	return fmt.Sprintf("%s Chamada de %s recebida · atenda no celular", icon, kind)
}

// onCallOffer registra a chamada recebida na conversa e notifica, com
// "Recusar" na notificação.
func (d *Daemon) onCallOffer(e *events.CallOffer) {
	ctx := context.Background()
	if e.GroupJID.User != "" {
		return // chamada em grupo: o celular avisa
	}
	from := d.normalize(ctx, e.From.ToNonAD())
	video := false
	if e.Data != nil {
		_, video = e.Data.GetOptionalChildByTag("video")
	}
	m := ipc.Message{
		ID:         "call-" + e.CallID,
		Chat:       from.String(),
		Sender:     from.String(),
		SenderName: d.contactName(ctx, from, ""),
		TS:         e.Timestamp.UnixMilli(),
		Kind:       "other",
		Text:       callText(video, callRinging, 0),
	}
	isNew, err := d.st.SaveMessage(m, nil, from.Server == types.GroupServer, true)
	if err != nil || !isNew {
		return
	}
	creator := e.CallCreator
	if creator.IsEmpty() {
		creator = e.From
	}
	lc := &liveCall{chat: m.Chat, msgID: m.ID, creator: creator.ToNonAD(), name: m.SenderName, video: video,
		offered: e.Timestamp}

	d.srv.Broadcast(ipc.EvMessage, m)
	d.addCall(e.CallID, lc)
	d.ensureName(from)
	c := d.pushChat(m.Chat)
	d.goSafe("aviso de ligação recebida", func() {
		id := d.notify(m, from, c.Name, "reject", "Recusar")
		callsMu.Lock()
		_, live := calls[e.CallID]
		done := !live || !lc.accepted.IsZero() || lc.rejected || lc.declined
		if !done {
			lc.notif = id
		}
		callsMu.Unlock()
		// Atendida ou terminada enquanto a notificação aparecia: fecha.
		if done && d.desk != nil {
			d.desk.close(id)
		}
	})
}

// addCall guarda a chamada e, se ainda está tocando, avisa as TUIs. A oferta
// antiga, que chega ao reconectar, entra só para o fim dela marcar a linha.
func (d *Daemon) addCall(id string, lc *liveCall) {
	callsMu.Lock()
	defer callsMu.Unlock()
	calls[id] = lc
	// min: relógio atrasado em relação ao do servidor não estica o limite.
	left := min(callRingLimit, time.Until(lc.offered.Add(callRingLimit)))
	if left <= 0 {
		lc.expired = true
		return
	}
	lc.expiry = d.afterFunc(left, "chamada expirou", func() { d.expireCall(id, lc) })
	d.broadcastCall(id, lc, ipc.CallRinging, lc.offered)
}

// expireCall: o toque passou do limite sem a chamada ser atendida nem
// terminar. Ela continua na lista, para um fim atrasado marcar a linha.
func (d *Daemon) expireCall(id string, lc *liveCall) {
	callsMu.Lock()
	defer callsMu.Unlock()
	if calls[id] != lc || !lc.accepted.IsZero() || lc.expired {
		return
	}
	lc.expired = true
	d.broadcastCall(id, lc, ipc.CallEnded, time.Now())
}

// ipcCall exige callsMu travado.
func ipcCall(id string, lc *liveCall, state string, since time.Time) ipc.Call {
	c := ipc.Call{ID: id, Chat: lc.chat, Msg: lc.msgID, Name: lc.name, Video: lc.video,
		State: state, Since: since.UnixMilli()}
	c.CanAnswer = state == ipc.CallRinging && lc.engine != nil
	c.Outgoing = lc.outgoing
	if s := lc.session; s != nil && (state == ipc.CallAnswered || state == ipc.CallCalling) {
		c.Here, c.Muted, c.Note = true, s.muted, s.note
		c.CameraOn, c.PeerVideo = s.cameraOn, s.peerVideo
		if len(s.participants) > 0 {
			c.Participants = slices.Clone(s.participants)
		}
	}
	return c
}

// broadcastCall exige callsMu travado.
func (d *Daemon) broadcastCall(id string, lc *liveCall, state string, since time.Time) {
	d.srv.Broadcast(ipc.EvCall, ipcCall(id, lc, state, since))
}

// stopTimer cancela o limite de toque ou de guarda; exige callsMu travado.
func (lc *liveCall) stopTimer() {
	if lc.expiry != nil {
		lc.expiry.Stop()
	}
}

// ongoingCalls são as chamadas tocando ou atendidas, da mais antiga à mais
// nova (OpCalls).
func (d *Daemon) ongoingCalls() []ipc.Call {
	callsMu.Lock()
	defer callsMu.Unlock()
	out := []ipc.Call{}
	for id, lc := range calls {
		switch {
		case lc.session != nil:
			state, since := lc.hereState()
			out = append(out, ipcCall(id, lc, state, since))
		case lc.ringing():
			out = append(out, ipcCall(id, lc, ipc.CallRinging, lc.offered))
		case !lc.accepted.IsZero() && !lc.rejected:
			out = append(out, ipcCall(id, lc, ipc.CallAnswered, lc.accepted))
		}
	}
	slices.SortFunc(out, func(a, b ipc.Call) int {
		return cmp.Or(cmp.Compare(a.Since, b.Since), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// onCallAccept: atendida em algum aparelho seu (o celular). Corrige a que
// outro aparelho tinha recusado. Depois do fim ou da recusa daqui, a chamada
// não está mais na lista e nada muda.
func (d *Daemon) onCallAccept(e *events.CallAccept) {
	d.log.Info("chamada atendida", "call", e.CallID, "from", e.From)
	if isOutgoing(e.CallID) {
		return
	}
	callsMu.Lock()
	lc := calls[e.CallID]
	if lc != nil && lc.session != nil {
		callsMu.Unlock()
		return // a ligação é daqui
	}
	if lc != nil && lc.accepted.IsZero() {
		lc.accepted = time.Now()
		lc.declined = false
		lc.stopTimer()
		d.broadcastCall(e.CallID, lc, ipc.CallAnswered, lc.accepted)
	}
	callsMu.Unlock()
	if lc == nil {
		return
	}
	d.closeCallNotif(lc)
	d.applyUpdate(lc.chat, lc.msgID, "other", callText(lc.video, callAnswered, 0), false, true)
}

// onCallReject: recusada em outro aparelho seu. A linha já mostra "recusada",
// mas a chamada fica guardada: outro aparelho ainda pode atender. Se já foi
// atendida, a recusa de um aparelho não muda nada.
func (d *Daemon) onCallReject(e *events.CallReject) {
	d.log.Info("chamada recusada", "call", e.CallID, "from", e.From)
	if isOutgoing(e.CallID) {
		return
	}
	callsMu.Lock()
	lc := calls[e.CallID]
	if lc == nil || lc.declined || !lc.accepted.IsZero() {
		callsMu.Unlock()
		return
	}
	lc.declined = true
	lc.stopTimer()
	lc.expiry = d.afterFunc(callHoldLimit, "esquecer chamada", func() { forgetCall(e.CallID, lc) })
	d.broadcastCall(e.CallID, lc, ipc.CallEnded, time.Now())
	callsMu.Unlock()
	d.closeCallNotif(lc)
	d.applyUpdate(lc.chat, lc.msgID, "other", callText(lc.video, callRejected, 0), false, true)
}

// forgetCall tira do mapa a chamada guardada que ninguém corrigiu.
func forgetCall(id string, lc *liveCall) {
	callsMu.Lock()
	defer callsMu.Unlock()
	if calls[id] == lc && lc.declined {
		delete(calls, id)
	}
}

// onCallTerminate: a chamada acabou para este aparelho. O motivo pode dizer o
// que outro fez; sem isso e sem ninguém atender, foi perdida.
func (d *Daemon) onCallTerminate(e *events.CallTerminate) {
	d.log.Info("chamada terminou", "call", e.CallID, "from", e.From, "reason", e.Reason)
	if isOutgoing(e.CallID) {
		return
	}
	state := ""
	switch e.Reason {
	case reasonAcceptedElsewhere:
		// Sem duração: este fim chega quando a chamada é atendida, não quando
		// ela acaba.
		state = callAnswered
	case reasonRejectedElsewhere:
		state = callRejected
	}
	d.finishCall(e.CallID, state)
}

// finishCall tira a chamada da lista e grava como ela acabou (state ""
// decide pelo que aconteceu: atendida, recusada ou perdida).
func (d *Daemon) finishCall(callID, state string) {
	callsMu.Lock()
	lc := calls[callID]
	delete(calls, callID)
	declined := false
	if lc != nil {
		declined = lc.declined
		lc.stopTimer()
		if !declined { // a guardada já saiu da tela como encerrada
			d.broadcastCall(callID, lc, ipc.CallEnded, time.Now())
		}
	}
	callsMu.Unlock()
	if lc == nil {
		return
	}
	if lc.session != nil {
		lc.session.release() // o microfone fecha antes de qualquer outra coisa
	}
	state, dur := callOutcome(lc, state, time.Now())
	if declined && state == callRejected {
		return // a linha já diz isso
	}
	text := callText(lc.video, state, dur)
	d.applyUpdate(lc.chat, lc.msgID, "other", text, false, true)
	if state != callMissed {
		d.closeCallNotif(lc)
		return
	}
	// Perdida: a notificação "tocando" vira "perdida" (sem o Recusar).
	callsMu.Lock()
	id := lc.notif
	callsMu.Unlock()
	if id != 0 && d.desk != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		icon := ""
		if av, err := d.avatar(ctx, lc.chat); err == nil && av != nil {
			icon = av.Preview
		}
		if _, err := d.desk.show(lc.chat, lc.name, text, icon, id); err != nil {
			d.log.Warn("notificação da chamada perdida", "err", err)
		}
	}
}

// isOutgoing: chamada feita daqui. O que o WhatsApp avisa sobre ela é tratado
// pela meowcaller, que chega ao daemon por OnPeerAccept e OnEnd.
func isOutgoing(id string) bool {
	callsMu.Lock()
	defer callsMu.Unlock()
	lc := calls[id]
	return lc != nil && lc.outgoing
}

// callOutcome decide como a chamada acabou: o estado dado, ou recusada,
// atendida (com a duração até now) ou perdida.
func callOutcome(lc *liveCall, state string, now time.Time) (string, time.Duration) {
	if lc.outgoing {
		switch {
		case !lc.accepted.IsZero():
			return callOutDone, now.Sub(lc.accepted)
		case state == callRejected:
			return callOutRejected, 0
		}
		return callOutUnanswered, 0
	}
	// Atendida aqui vale mais que o que outro aparelho disser, menos que outro
	// atendeu (aí a ligação não ficou aqui).
	if lc.session != nil && !lc.rejected && state != callAnswered {
		return callHere, now.Sub(lc.accepted)
	}
	switch {
	case state != "":
		return state, 0
	case lc.rejected || lc.declined:
		return callRejected, 0
	case !lc.accepted.IsZero():
		return callAnswered, now.Sub(lc.accepted)
	}
	return callMissed, 0
}

func (d *Daemon) closeCallNotif(lc *liveCall) {
	callsMu.Lock()
	id := lc.notif
	lc.notif = 0
	callsMu.Unlock()
	if d.desk != nil {
		d.desk.close(id)
	}
}

var errNoCall = errors.New("essa chamada já terminou")

// ringingCall é a chamada que está tocando na conversa: a da mensagem msgID,
// ou (msgID vazio) a mais recente. Exige callsMu travado.
func ringingCall(chat, msgID string) (string, *liveCall) {
	var id string
	var lc *liveCall
	for k, c := range calls {
		if c.chat != chat || msgID != "" && c.msgID != msgID || !c.ringing() {
			continue
		}
		if lc == nil || c.offered.After(lc.offered) || c.offered.Equal(lc.offered) && k > id {
			id, lc = k, c
		}
	}
	return id, lc
}

// rejectCall recusa a chamada que está tocando: a da mensagem msgID, ou
// (msgID vazio) a mais recente que estiver tocando na conversa.
func (d *Daemon) rejectCall(ctx context.Context, chat, msgID string) error {
	callsMu.Lock()
	id, lc := ringingCall(chat, msgID)
	callsMu.Unlock()
	if lc == nil {
		return errNoCall
	}
	reject := d.cli.RejectCall
	if d.rejectFn != nil {
		reject = d.rejectFn
	}
	callsMu.Lock()
	engine := lc.engine
	callsMu.Unlock()
	if engine != nil {
		// A recusa sai pela biblioteca, que assim também desfaz a parte dela.
		reject = func(context.Context, types.JID, string) error { return engine.Reject() }
	}
	if err := reject(ctx, lc.creator, id); err != nil {
		return err
	}
	callsMu.Lock()
	lc.rejected = true
	callsMu.Unlock()
	// O fim da chamada (CallTerminate) pode não vir para quem recusou.
	d.finishCall(id, callRejected)
	return nil
}

// actionFromNotification: botão da notificação ("reject" na chamada).
func (d *Daemon) actionFromNotification(chat, key string) {
	if key != "reject" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := d.rejectCall(ctx, chat, ""); err != nil && !errors.Is(err, errNoCall) {
		d.log.Warn("recusando chamada", "err", err)
	}
}
