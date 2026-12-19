package wa

// Ligar e atender chamadas de voz aqui ([calls] answer, experimental). A sinalização
// que mostra e recusa chamadas (calls.go) continua sendo a do whatsmeow; a
// meowcaller entra só para o áudio, e só com a opção ligada: sem ela, nenhum
// cliente é criado e o aparelho não participa da chamada.
//
// Regra do microfone: ele só abre depois de atender, e a ligação não pode
// ficar sem quem a desligue. Ela acaba se a TUI que atendeu desconectar, se o
// daemon sair, no logout e depois de callSilenceLimit sem áudio do outro lado
// (o aviso de fim pode se perder).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/voice"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller"
)

// callHandle é o que o daemon usa de uma *meowcaller.Call.
type callHandle interface {
	Receive(meowcaller.AudioSink)
	Play(meowcaller.AudioSource) *meowcaller.Player
	ReceiveVideo(meowcaller.VideoSink)
	SendVideo([]byte) error
	StartVideo() error
	AcceptVideo() error
	StopVideo() error
	SetVideoEnabled(bool) error
	OnVideoState(func(meowcaller.VideoState))
	AddParticipant(context.Context, string) error
	OnGroupState(func(meowcaller.GroupCallState))
	Answer() error
	Reject() error
	Hangup() error
	OnEnd(func(reason string))
	OnPeerAccept(func())
	State() meowcaller.CallPhase
}

type callMic interface {
	meowcaller.AudioSource
	Start() error
	ToggleMute() bool
}

type callSpeaker interface {
	meowcaller.AudioSink
	Stats() voice.SpeakerStats
}

type callCamera interface {
	Start() error
	Close() error
}

type callVideoDecoder interface {
	meowcaller.VideoSink
}

// callSession é a ligação atendida aqui. Os campos de estado mudam com callsMu travado.
type callSession struct {
	conn         uint64 // a TUI que atendeu
	muted        bool
	cameraOn     bool
	peerVideo    bool
	participants []string
	note         string
	frameSeq     atomic.Uint64

	once   sync.Once
	mu     sync.Mutex
	mic    callMic
	spk    callSpeaker
	cam    callCamera
	vdec   callVideoDecoder
	closed bool
	done   chan struct{}
}

// attach entrega o áudio à sessão; se ela já acabou, fecha o que chegou.
func (s *callSession) attach(mic callMic, spk callSpeaker) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		_ = mic.Close()
		_ = spk.Close()
		return false
	}
	s.mic, s.spk = mic, spk
	return true
}

// release fecha o microfone, o alto-falante, a câmera e o decoder. Pode ser chamada várias vezes.
func (s *callSession) release() {
	s.once.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.closed = true
		close(s.done)
		if s.cam != nil {
			_ = s.cam.Close()
			s.cam = nil
		}
		if s.vdec != nil {
			_ = s.vdec.Close()
			s.vdec = nil
		}
		if s.mic != nil {
			_ = s.mic.Close()
		}
		if s.spk != nil {
			_ = s.spk.Close()
		}
	})
}

// callSilenceLimit: sem nenhum áudio do outro lado por esse tempo, a ligação é
// desligada. Folgado de propósito: numa ligação normal há pausas longas sem
// quadro nenhum.
var (
	callSilenceLimit = 2 * time.Minute
	callSilenceCheck = 5 * time.Second
)

var (
	errCantAnswer = errors.New("essa chamada só dá para atender no celular")
	errBusyCall   = errors.New("você já está numa ligação")
	errNotInCall  = errors.New("não há ligação atendida aqui")
)

// newCallClient cria a pilha de chamadas sobre o whatsmeow; nos testes, falsa.
var newCallClient = func(d *Daemon) error {
	var broken bool
	log := zerolog.New(slogWriter{d.log}).Level(zerolog.InfoLevel)
	// Sem diagnóstico (diag.Recorder), que gravaria a chave das chamadas.
	mc := meowcaller.NewClient(d.cli, meowcaller.WithLogger(log), meowcaller.WithOfferGate(
		func(o meowcaller.Offer) bool { return !broken && d.offerGate(o) }))
	mc.OnIncomingCall(func(c *meowcaller.Call) { d.attachCall(c.ID(), c) })
	err := mc.HookError()
	if err == nil {
		d.dialCall = func(ctx context.Context, target string, video bool) (callHandle, string, error) {
			c, err := mc.CallWithOptions(ctx, target, meowcaller.CallOptions{Video: video})
			if err != nil {
				return nil, "", err
			}
			return c, c.ID(), nil
		}
	}
	if err != nil {
		// Os avisos de oferta ainda chegam a ela: o filtro passa a recusar tudo.
		broken = true
		return err
	}
	return nil
}

// slogWriter leva o log da meowcaller (uma linha JSON por escrita) ao do daemon.
type slogWriter struct{ log *slog.Logger }

func (w slogWriter) Write(p []byte) (int, error) {
	w.log.Info("meowcaller", "evento", strings.TrimSpace(string(p)))
	return len(p), nil
}

var lookPath = exec.LookPath

// enableCalls liga o atendimento, se a configuração pedir.
func (d *Daemon) enableCalls() {
	if !d.cfg.Calls.Answer {
		return
	}
	if _, err := lookPath("gst-launch-1.0"); err != nil {
		d.log.Error("[calls] answer: sem o gst-launch-1.0 não há áudio; atendimento desligado", "err", err)
		return
	}
	if err := newCallClient(d); err != nil {
		d.log.Error("[calls] answer: a biblioteca de chamadas não funciona com este whatsmeow; atendimento desligado", "err", err)
		return
	}
	d.mu.Lock()
	d.status.CanCall = true
	d.mu.Unlock()
	d.log.Info("chamadas de voz ligadas")
}

// offerGate roda antes de a biblioteca responder qualquer coisa à oferta. O
// que ela recusa continua aparecendo e podendo ser recusado (calls.go).
func (d *Daemon) offerGate(o meowcaller.Offer) bool {
	if o.Group {
		return false
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	return inCall() == ""
}

// inCall devolve o id da ligação atendida aqui; exige callsMu travado.
func inCall() string {
	for id, lc := range calls {
		if lc.session != nil {
			return id
		}
	}
	return ""
}

// attachCall liga a chamada da biblioteca à registrada em onCallOffer e avisa
// as TUIs de que dá para atender.
func (d *Daemon) attachCall(id string, h callHandle) {
	// Já tocando: sem destino, a biblioteca guardaria o áudio e o despejaria
	// de uma vez ao atender.
	h.Receive(voice.Discard{})
	callsMu.Lock()
	lc := calls[id]
	if lc != nil {
		lc.engine = h
		if lc.ringing() {
			d.broadcastCall(id, lc, ipc.CallRinging, lc.offered)
		}
	}
	callsMu.Unlock()
	if lc != nil {
		h.OnEnd(func(reason string) { d.engineEnded(id, lc, reason) })
	}
}

// engineEnded: a biblioteca deu a chamada por encerrada. Quando o fim vem do
// WhatsApp, calls.go já tratou dele; sobra o que só ela sabe (o servidor
// recusou o aceite, por exemplo).
func (d *Daemon) engineEnded(id string, lc *liveCall, reason string) {
	callsMu.Lock()
	current := calls[id] == lc
	here := current && lc.session != nil
	if current && !here {
		lc.engine = nil
		if lc.ringing() {
			d.broadcastCall(id, lc, ipc.CallRinging, lc.offered)
		}
	}
	callsMu.Unlock()
	if here {
		d.log.Info("ligação encerrada", "call", id, "reason", reason)
		state := ""
		if reason == "rejected" {
			state = callRejected // só pesa na feita daqui e não atendida
		}
		d.finishCall(id, state)
	}
}

func (d *Daemon) callAudio(onFail func(string)) (callMic, callSpeaker, error) {
	if d.callAudioFn != nil {
		return d.callAudioFn(onFail)
	}
	out := slogWriter{d.log.With("mod", "voz")}
	spk, err := voice.NewSpeaker(voice.SpeakerArgv, out, nil, func() { onFail("o som da ligação parou") })
	if err != nil {
		return nil, nil, err
	}
	mic := voice.NewMic(voice.MicArgv, out, func() { onFail("o microfone parou: o outro lado não ouve você") })
	return mic, spk, nil
}

func (d *Daemon) openCallCamera(onAU func([]byte) error, onFail func(string)) (callCamera, error) {
	if d.callCameraFn != nil {
		return d.callCameraFn(onAU, onFail)
	}
	enc := voice.DetectVideoEncoder()
	if enc == "" {
		return nil, errors.New("nenhum encoder H.264 instalado (openh264enc ou x264enc)")
	}
	out := slogWriter{d.log.With("mod", "video")}
	cam, err := voice.NewCamera(voice.CameraArgv(enc), out, onAU, func() { onFail("a câmera parou") })
	if err != nil {
		return nil, err
	}
	if err := cam.Start(); err != nil {
		_ = cam.Close()
		return nil, err
	}
	return cam, nil
}

func (d *Daemon) openCallDecoder(onFrame func(path string, w, h int), onFail func(string)) (callVideoDecoder, error) {
	if d.callDecoderFn != nil {
		return d.callDecoderFn(onFrame, onFail)
	}
	dec := voice.DetectVideoDecoder()
	if dec == "" {
		return nil, errors.New("nenhum decoder H.264 instalado (openh264dec ou avdec_h264)")
	}
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("zapterm-call-%d", os.Getpid()))
	out := slogWriter{d.log.With("mod", "video")}
	return voice.NewVideoDecoder(voice.VideoDecoderArgv(dec), dir, out, onFrame, func() { onFail("o vídeo recebido parou") })
}

func (d *Daemon) ensureVideoDecoder(id string, s *callSession, engine callHandle) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errNotInCall
	}
	if s.vdec != nil {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	vdec, err := d.openCallDecoder(func(path string, w, h int) {
		seq := s.frameSeq.Add(1)
		d.srv.Broadcast(ipc.EvCallFrame, ipc.CallFrame{
			ID:     id,
			Path:   path,
			Width:  w,
			Height: h,
			Seq:    seq,
		})
	}, func(note string) { d.callNote(s, note) })
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed || s.vdec != nil {
		s.mu.Unlock()
		_ = vdec.Close()
		return nil
	}
	s.vdec = vdec
	s.mu.Unlock()
	engine.ReceiveVideo(vdec)
	return nil
}

func (d *Daemon) startSessionCamera(s *callSession, engine callHandle) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errNotInCall
	}
	if s.cam != nil {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	cam, err := d.openCallCamera(func(au []byte) error {
		return engine.SendVideo(au)
	}, func(note string) {
		d.callNote(s, note)
		d.goSafe("desligar estado da câmera", func() {
			s.stopSessionCamera()
			callsMu.Lock()
			if id := inCall(); id != "" {
				if lc := calls[id]; lc != nil && lc.session == s {
					s.cameraOn = false
					state, since := lc.hereState()
					d.broadcastCall(id, lc, state, since)
				}
			}
			callsMu.Unlock()
		})
	})
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed || s.cam != nil {
		s.mu.Unlock()
		_ = cam.Close()
		return nil
	}
	s.cam = cam
	s.mu.Unlock()
	return nil
}

func (s *callSession) stopSessionCamera() {
	s.mu.Lock()
	cam := s.cam
	s.cam = nil
	s.mu.Unlock()
	if cam != nil {
		_ = cam.Close()
	}
}

func (d *Daemon) bindCallCallbacks(id string, lc *liveCall, s *callSession, engine callHandle) {
	engine.OnVideoState(func(st meowcaller.VideoState) {
		if st.Upgrade {
			if err := engine.AcceptVideo(); err != nil {
				d.log.Warn("aceitando upgrade de vídeo", "call", id, "err", err)
			}
			if err := d.ensureVideoDecoder(id, s, engine); err != nil {
				d.log.Warn("abrindo decoder de vídeo no upgrade", "call", id, "err", err)
				d.callNote(s, "vídeo indisponível: "+err.Error())
			}
		}
		callsMu.Lock()
		if calls[id] == lc && lc.session == s {
			if st.Upgrade {
				lc.video = true
			}
			s.peerVideo = st.Active
			state, since := lc.hereState()
			d.broadcastCall(id, lc, state, since)
		}
		callsMu.Unlock()
	})
	engine.OnGroupState(func(gs meowcaller.GroupCallState) {
		me := d.cli.Store.ID
		meLID := d.cli.Store.LID
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var names []string
		for _, p := range gs.Participants {
			jid := p.PN
			if jid.IsEmpty() {
				jid = p.JID
			}
			if jid.IsEmpty() {
				continue
			}
			if me != nil && jid.User == me.User || meLID.User != "" && jid.User == meLID.User {
				continue
			}
			name := d.contactName(ctx, jid.ToNonAD(), "")
			if name == "" {
				name = jid.User
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		callsMu.Lock()
		if calls[id] == lc && lc.session == s {
			s.participants = names
			state, since := lc.hereState()
			d.broadcastCall(id, lc, state, since)
		}
		callsMu.Unlock()
	})
}

func (d *Daemon) startCallVideoMedia(id string, lc *liveCall, s *callSession, engine callHandle) {
	if err := d.ensureVideoDecoder(id, s, engine); err != nil {
		d.log.Warn("abrindo decoder de vídeo", "call", id, "err", err)
		d.callNote(s, "vídeo recebido indisponível: "+err.Error())
	}
	if err := d.startSessionCamera(s, engine); err != nil {
		d.log.Warn("abrindo webcam", "call", id, "err", err)
		d.callNote(s, "câmera indisponível: "+err.Error())
		return
	}
	callsMu.Lock()
	if calls[id] == lc && lc.session == s {
		s.cameraOn = true
		state, since := lc.hereState()
		d.broadcastCall(id, lc, state, since)
	}
	callsMu.Unlock()
}

// answerCall atende a chamada que está tocando: a da mensagem msgID, ou
// (msgID vazio) a mais recente da conversa. conn é a TUI que atende.
func (d *Daemon) answerCall(conn uint64, chat, msgID string) error {
	callsMu.Lock()
	if inCall() != "" {
		callsMu.Unlock()
		return errBusyCall
	}
	id, lc := ringingCall(chat, msgID)
	switch {
	case lc == nil:
		callsMu.Unlock()
		return errNoCall
	case lc.engine == nil:
		callsMu.Unlock()
		return errCantAnswer
	}
	// A sessão já reserva a ligação: outro pedido não atende junto.
	s := &callSession{conn: conn, done: make(chan struct{})}
	lc.session, lc.accepted = s, time.Now()
	lc.stopTimer()
	engine := lc.engine
	callsMu.Unlock()

	mic, spk, err := d.callAudio(func(note string) { d.callNote(s, note) })
	if err != nil {
		d.giveUp(id, lc, true)
		return fmt.Errorf("não deu para abrir o áudio: %w", err)
	}
	if !s.attach(mic, spk) {
		return errNoCall // acabou enquanto o áudio abria
	}
	// A ordem importa: destino e origem antes de atender.
	engine.Receive(spk)
	engine.Play(mic)
	d.bindCallCallbacks(id, lc, s, engine)
	if err := engine.Answer(); err != nil {
		d.giveUp(id, lc, false) // nada foi aceito, e a biblioteca não tenta de novo
		return fmt.Errorf("não deu para atender: %w", err)
	}
	if err := mic.Start(); err != nil {
		select {
		case <-s.done:
			return errNoCall // acabou enquanto atendia; o microfone não abriu
		default:
		}
		d.endCall(id, lc)
		return fmt.Errorf("não deu para abrir o microfone: %w", err)
	}
	if lc.video {
		d.startCallVideoMedia(id, lc, s, engine)
	}
	callsMu.Lock()
	current := calls[id] == lc
	if current {
		d.broadcastCall(id, lc, ipc.CallAnswered, lc.accepted)
	}
	callsMu.Unlock()
	if !current {
		return errNoCall
	}
	d.closeCallNotif(lc)
	d.applyUpdate(lc.chat, lc.msgID, "other", callText(lc.video, callHere, 0), false, true)
	d.goSafe("silêncio da chamada", func() { d.watchSilence(id, lc, s, spk, callSilenceCheck, callSilenceLimit) })
	return nil
}

// giveUp desfaz um atendimento que não chegou a sair: a chamada continua
// tocando nos outros aparelhos, como antes do pedido. retry: dá para tentar
// atender de novo aqui.
func (d *Daemon) giveUp(id string, lc *liveCall, retry bool) {
	callsMu.Lock()
	defer callsMu.Unlock()
	if calls[id] != lc {
		return
	}
	lc.session.release()
	lc.session, lc.accepted = nil, time.Time{}
	if !retry {
		lc.engine = nil
	}
	if left := min(callRingLimit, time.Until(lc.offered.Add(callRingLimit))); left > 0 {
		lc.expiry = d.afterFunc(left, "chamada expirou", func() { d.expireCall(id, lc) })
		d.broadcastCall(id, lc, ipc.CallRinging, lc.offered)
		return
	}
	lc.expired = true
	d.broadcastCall(id, lc, ipc.CallEnded, time.Now())
}

// endCall desliga a ligação atendida aqui: fecha o áudio, grava a linha e só
// então avisa o outro lado, o que pode demorar sem rede.
func (d *Daemon) endCall(id string, lc *liveCall) {
	callsMu.Lock()
	current := calls[id] == lc
	engine := lc.engine
	callsMu.Unlock()
	if !current {
		return
	}
	d.finishCall(id, "")
	if engine == nil {
		return // a ligação feita aqui ainda não tinha saído
	}
	if err := engine.Hangup(); err != nil {
		d.log.Warn("avisando que a ligação acabou", "call", id, "err", err)
	}
}

// ongoingHere devolve a ligação atendida aqui.
func ongoingHere() (string, *liveCall) {
	callsMu.Lock()
	defer callsMu.Unlock()
	id := inCall()
	return id, calls[id]
}

func (d *Daemon) hangupCall() error {
	id, lc := ongoingHere()
	if lc == nil {
		return errNotInCall
	}
	d.endCall(id, lc)
	return nil
}

// hangupAll desliga o que houver, quando o daemon sai ou a sessão acaba.
func (d *Daemon) hangupAll() {
	if id, lc := ongoingHere(); lc != nil {
		d.endCall(id, lc)
	}
}

// hangupFrom desliga a ligação que a TUI desconectada tinha atendido.
func (d *Daemon) hangupFrom(conn uint64) {
	id, lc := ongoingHere()
	if lc == nil {
		return
	}
	callsMu.Lock()
	mine := lc.session != nil && lc.session.conn == conn
	callsMu.Unlock()
	if mine {
		d.log.Info("a TUI que atendeu desconectou; desligando", "call", id)
		d.endCall(id, lc)
	}
}

func (d *Daemon) muteCall(on bool) error {
	callsMu.Lock()
	defer callsMu.Unlock()
	id := inCall()
	if id == "" {
		return errNotInCall
	}
	lc := calls[id]
	s := lc.session
	if s.muted == on {
		return nil
	}
	s.mu.Lock()
	mic := s.mic
	s.mu.Unlock()
	if mic == nil {
		return errors.New("a ligação ainda está sendo atendida")
	}
	s.muted = mic.ToggleMute()
	state, since := lc.hereState()
	d.broadcastCall(id, lc, state, since)
	return nil
}

func (d *Daemon) toggleCallVideo(on bool) error {
	callsMu.Lock()
	id := inCall()
	if id == "" {
		callsMu.Unlock()
		return errNotInCall
	}
	lc := calls[id]
	s := lc.session
	engine := lc.engine
	wasVideo := lc.video
	callsMu.Unlock()

	if engine == nil {
		return errors.New("a ligação ainda está sendo estabelecida")
	}

	if on {
		if !wasVideo {
			if err := engine.StartVideo(); err != nil {
				return fmt.Errorf("não deu para iniciar o vídeo: %w", err)
			}
			callsMu.Lock()
			if calls[id] == lc {
				lc.video = true
			}
			callsMu.Unlock()
		} else {
			if err := engine.SetVideoEnabled(true); err != nil {
				return fmt.Errorf("não deu para ligar a câmera: %w", err)
			}
		}
		if err := d.ensureVideoDecoder(id, s, engine); err != nil {
			d.log.Warn("abrindo decoder de vídeo", "call", id, "err", err)
			d.callNote(s, "vídeo recebido indisponível: "+err.Error())
		}
		if err := d.startSessionCamera(s, engine); err != nil {
			d.log.Warn("abrindo webcam", "call", id, "err", err)
			return fmt.Errorf("não deu para abrir a câmera: %w", err)
		}
		callsMu.Lock()
		if calls[id] == lc && lc.session == s {
			s.cameraOn = true
			state, since := lc.hereState()
			d.broadcastCall(id, lc, state, since)
		}
		callsMu.Unlock()
		return nil
	}

	s.stopSessionCamera()
	if err := engine.SetVideoEnabled(false); err != nil {
		if stopErr := engine.StopVideo(); stopErr != nil {
			d.log.Warn("desligando vídeo na chamada", "call", id, "err", err, "stop_err", stopErr)
		}
	}
	callsMu.Lock()
	if calls[id] == lc && lc.session == s {
		s.cameraOn = false
		state, since := lc.hereState()
		d.broadcastCall(id, lc, state, since)
	}
	callsMu.Unlock()
	return nil
}

func (d *Daemon) addCallParticipant(ctx context.Context, chat string) error {
	jid, err := d.callTarget(chat)
	if err != nil {
		return err
	}
	callsMu.Lock()
	id := inCall()
	if id == "" {
		callsMu.Unlock()
		return errNotInCall
	}
	lc := calls[id]
	s := lc.session
	engine := lc.engine
	callsMu.Unlock()

	if engine == nil {
		return errors.New("a ligação ainda está sendo estabelecida")
	}
	addCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := engine.AddParticipant(addCtx, jid.String()); err != nil {
		return fmt.Errorf("não deu para adicionar pessoa: %w", err)
	}
	name := d.contactName(addCtx, jid, "")
	if name == "" {
		name = jid.User
	}
	callsMu.Lock()
	if calls[id] == lc && lc.session == s {
		if !slices.Contains(s.participants, name) {
			s.participants = append(s.participants, name)
		}
		state, since := lc.hereState()
		d.broadcastCall(id, lc, state, since)
	}
	callsMu.Unlock()
	return nil
}

// callNote mostra nas TUIs um problema no áudio da ligação. Roda numa
// goroutine à parte: o aviso pode vir de dentro do próprio áudio.
func (d *Daemon) callNote(s *callSession, note string) {
	d.goSafe("aviso da ligação", func() {
		callsMu.Lock()
		defer callsMu.Unlock()
		id := inCall()
		if lc := calls[id]; lc != nil && lc.session == s {
			d.log.Warn("áudio da ligação", "call", id, "problema", note)
			s.note = note
			state, since := lc.hereState()
			d.broadcastCall(id, lc, state, since)
		}
	})
}

// watchSilence desliga a ligação que parou de receber áudio.
func (d *Daemon) watchSilence(id string, lc *liveCall, s *callSession, spk callSpeaker, every, limit time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var frames int64
	heard := time.Now()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
		}
		if n := spk.Stats().Frames; n != frames {
			frames, heard = n, time.Now()
			continue
		}
		if time.Since(heard) >= limit {
			d.log.Warn("sem áudio do outro lado; desligando", "call", id, "limite", limit)
			d.endCall(id, lc)
			return
		}
	}
}
