package wa

import (
	"errors"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/config"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/voice"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller"
)

// Atender aqui. A chamada da biblioteca e o áudio são falsos: nada abre o
// microfone nem toca som.

// registro guarda, em ordem, o que aconteceu com a chamada e o áudio.
type registro struct {
	mu    sync.Mutex
	itens []string
}

func (r *registro) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.itens = append(r.itens, s)
}

func (r *registro) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.itens)
}

func (r *registro) count(s string) int {
	n := 0
	for _, i := range r.all() {
		if i == s {
			n++
		}
	}
	return n
}

type fakeEngine struct {
	log       *registro
	answerErr error
	during    func() // roda dentro do Answer

	mu    sync.Mutex
	sink  meowcaller.AudioSink
	onEnd func(string)
}

func (e *fakeEngine) Receive(s meowcaller.AudioSink) {
	e.mu.Lock()
	e.sink = s
	e.mu.Unlock()
	if _, ok := s.(voice.Discard); ok {
		e.log.add("destino descarte")
	} else {
		e.log.add("destino alto-falante")
	}
}

func (e *fakeEngine) Play(meowcaller.AudioSource) *meowcaller.Player {
	e.log.add("origem microfone")
	return nil
}

func (e *fakeEngine) Answer() error {
	e.log.add("atender")
	if e.during != nil {
		e.during()
	}
	return e.answerErr
}

func (e *fakeEngine) Reject() error { e.log.add("recusar"); return nil }
func (e *fakeEngine) Hangup() error {
	e.log.add("desligar")
	e.end("hangup") // como a biblioteca, avisa antes de voltar
	return nil
}

func (e *fakeEngine) OnEnd(fn func(string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onEnd = fn
}

func (e *fakeEngine) end(reason string) {
	e.mu.Lock()
	fn := e.onEnd
	e.mu.Unlock()
	if fn != nil {
		fn(reason)
	}
}

type fakeAudio struct {
	log      *registro
	startErr error
	onFail   func(string)

	mu     sync.Mutex
	open   bool // microfone aberto
	closed bool
	muted  bool
	frames int64
}

func (a *fakeAudio) set(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f()
}

func (a *fakeAudio) micOpen() (open bool) {
	a.set(func() { open = a.open })
	return
}

type fakeMic struct{ a *fakeAudio }

func (m fakeMic) ReadFrame() ([]float32, error) { return nil, io.EOF }
func (m fakeMic) Start() error {
	m.a.mu.Lock()
	defer m.a.mu.Unlock()
	if m.a.closed {
		return errors.New("fechado")
	}
	if m.a.startErr != nil {
		return m.a.startErr
	}
	m.a.open = true
	m.a.log.add("abrir microfone")
	return nil
}
func (m fakeMic) Close() error {
	m.a.set(func() {
		if !m.a.closed {
			m.a.log.add("fechar microfone")
		}
		m.a.open, m.a.closed = false, true
	})
	return nil
}
func (m fakeMic) ToggleMute() (muted bool) {
	m.a.set(func() { m.a.muted = !m.a.muted; muted = m.a.muted })
	return
}

type fakeSpeaker struct{ a *fakeAudio }

func (s fakeSpeaker) WriteFrame([]float32) error { return nil }
func (s fakeSpeaker) Close() error               { return nil }
func (s fakeSpeaker) Stats() (st voice.SpeakerStats) {
	s.a.set(func() { st.Frames = s.a.frames })
	return
}

type answering struct {
	*callDaemon
	engine *fakeEngine
	audio  *fakeAudio
	log    *registro
}

// ringingHere: uma chamada tocando que dá para atender aqui.
func ringingHere(t *testing.T) *answering {
	t.Helper()
	d := daemonComChamadas(t)
	log := &registro{}
	a := &answering{callDaemon: d, log: log, engine: &fakeEngine{log: log}, audio: &fakeAudio{log: log}}
	d.callAudioFn = func(onFail func(string)) (callMic, callSpeaker, error) {
		a.audio.set(func() { a.audio.onFail = onFail })
		return fakeMic{a.audio}, fakeSpeaker{a.audio}, nil
	}
	d.offer(time.Now())
	d.expect(ipc.CallRinging)
	d.attachCall(testCallID, a.engine)
	if c := d.next(); c.State != ipc.CallRinging || !c.CanAnswer {
		t.Fatalf("depois de ligar à biblioteca: %+v", c)
	}
	return a
}

func (a *answering) op(req ipc.Request) error {
	if req.Chat == "" {
		req.Chat = callerJID
	}
	return a.cli.Call(req, nil)
}

func (a *answering) answer() {
	a.t.Helper()
	if err := a.op(ipc.Request{Op: ipc.OpAnswerCall, Msg: "call-" + testCallID}); err != nil {
		a.t.Fatal(err)
	}
	if c := a.next(); c.State != ipc.CallAnswered || !c.Here || c.CanAnswer {
		a.t.Fatalf("depois de atender: %+v", c)
	}
}

// ended confere o fim: evento, microfone fechado e a linha.
func (a *answering) ended(line string) {
	a.t.Helper()
	a.expect(ipc.CallEnded)
	if a.audio.micOpen() {
		a.t.Fatal("o microfone ficou aberto")
	}
	if got := a.states(); got != "" || a.line() != line {
		a.t.Fatalf("vivas %q, linha %q", got, a.line())
	}
}

const lineHere = "📞 Chamada de voz · atendida aqui"

func TestSemAOpcaoNenhumClienteDeChamadasECriado(t *testing.T) {
	if config.Defaults().Calls.Answer {
		t.Fatal("atender precisa vir desligado")
	}
	created := 0
	old, oldLook := newCallClient, lookPath
	newCallClient = func(*Daemon) error { created++; return nil }
	lookPath = func(string) (string, error) { return "/bin/gst", nil }
	t.Cleanup(func() { newCallClient, lookPath = old, oldLook })
	d := daemonSemSessao(t)
	d.cfg = config.Defaults()
	d.enableCalls()
	if created != 0 {
		t.Fatal("criou sem a opção")
	}
	d.cfg.Calls.Answer = true
	d.enableCalls()
	if created != 1 {
		t.Fatalf("com a opção: %d", created)
	}
	lookPath = func(string) (string, error) { return "", errors.New("sem gst") }
	d.enableCalls()
	if created != 1 {
		t.Fatal("criou sem ter como tocar o áudio")
	}
}

// Com a opção ligada, o cliente de verdade se liga ao whatsmeow em uso.
func TestClienteDeChamadasSeLiga(t *testing.T) {
	d, _ := daemonPareado(t)
	if err := newCallClient(d); err != nil {
		t.Fatal(err)
	}
}

func TestFiltroDeOfertas(t *testing.T) {
	a := ringingHere(t)
	if !a.offerGate(meowcaller.Offer{}) {
		t.Fatal("voz 1:1 barrada")
	}
	if a.offerGate(meowcaller.Offer{Group: true}) || a.offerGate(meowcaller.Offer{Video: true}) {
		t.Fatal("grupo ou vídeo passaram")
	}
	a.answer()
	if a.offerGate(meowcaller.Offer{}) {
		t.Fatal("segunda chamada passou no meio de uma ligação")
	}
}

func TestAtenderEDesligar(t *testing.T) {
	a := ringingHere(t)
	if a.audio.micOpen() || a.log.count("abrir microfone") != 0 {
		t.Fatal("microfone aberto com a chamada tocando")
	}
	a.answer()
	want := []string{"destino descarte", "destino alto-falante", "origem microfone", "atender", "abrir microfone"}
	if got := a.log.all(); !slices.Equal(got, want) {
		t.Fatalf("ordem: %q", got)
	}
	if got := a.line(); got != lineHere {
		t.Fatalf("linha: %q", got)
	}
	if got := a.live(); len(got) != 1 || !got[0].Here {
		t.Fatalf(`"calls": %+v`, got)
	}
	a.backdateAccept(65 * time.Second)
	if err := a.op(ipc.Request{Op: ipc.OpHangupCall}); err != nil {
		t.Fatal(err)
	}
	a.ended(lineHere + " · 1:05")
	got := a.log.all()
	if slices.Index(got, "fechar microfone") > slices.Index(got, "desligar") || a.log.count("desligar") != 1 {
		t.Fatalf("o microfone fecha antes de avisar a rede: %q", got)
	}
	if err := a.op(ipc.Request{Op: ipc.OpHangupCall}); err == nil || err.Error() != errNotInCall.Error() {
		t.Fatalf("desligar de novo: %v", err)
	}
}

// O que outros aparelhos anunciam não tira a ligação daqui nem troca a linha.
func TestEventosDeOutrosAparelhosDuranteALigacao(t *testing.T) {
	a := ringingHere(t)
	a.answer()
	stepAccept.do(a.callDaemon)
	stepReject.do(a.callDaemon)
	a.quiet(150 * time.Millisecond)
	if a.line() != lineHere || !a.audio.micOpen() {
		t.Fatalf("linha %q, microfone %v", a.line(), a.audio.micOpen())
	}
}

func TestFimVindoDeFora(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*answering)
		line string
	}{
		"o outro lado desliga":                    {func(a *answering) { terminate("").do(a.callDaemon) }, lineHere},
		"o motivo diz recusada":                   {func(a *answering) { stepRejectedElsewhere.do(a.callDaemon) }, lineHere},
		"outro aparelho ficou com ela":            {func(a *answering) { stepAcceptedElsewhere.do(a.callDaemon) }, lineAnswered},
		"a biblioteca encerra (erro do servidor)": {func(a *answering) { a.engine.end("server:500") }, lineHere},
	} {
		t.Run(name, func(t *testing.T) {
			a := ringingHere(t)
			a.answer()
			c.end(a)
			a.ended(c.line)
		})
	}
}

func TestMudo(t *testing.T) {
	a := ringingHere(t)
	if err := a.op(ipc.Request{Op: ipc.OpMuteCall, Text: "1"}); err == nil {
		t.Fatal("mudo sem ligação")
	}
	a.answer()
	for _, on := range []string{"1", "1", "0"} {
		if err := a.op(ipc.Request{Op: ipc.OpMuteCall, Text: on}); err != nil {
			t.Fatal(err)
		}
		if got := a.live()[0].Muted; got != (on == "1") {
			t.Fatalf("mudo %q: %v", on, got)
		}
		var muted bool
		a.audio.set(func() { muted = a.audio.muted })
		if muted != (on == "1") {
			t.Fatalf("microfone mudo %q: %v", on, muted)
		}
	}
}

func TestNaoDaParaAtender(t *testing.T) {
	t.Run("sem a biblioteca (opção desligada, vídeo)", func(t *testing.T) {
		d := daemonComChamadas(t)
		d.callAudioFn = func(func(string)) (callMic, callSpeaker, error) {
			t.Error("abriu o áudio")
			return nil, nil, errors.New("não")
		}
		d.offer(time.Now())
		if c := d.next(); c.CanAnswer {
			t.Fatal("ofereceu atender")
		}
		err := d.cli.Call(ipc.Request{Op: ipc.OpAnswerCall, Chat: callerJID}, nil)
		if err == nil || err.Error() != errCantAnswer.Error() {
			t.Fatalf("erro: %v", err)
		}
	})
	t.Run("já terminou", func(t *testing.T) {
		a := ringingHere(t)
		terminate("").do(a.callDaemon)
		if err := a.op(ipc.Request{Op: ipc.OpAnswerCall}); err == nil {
			t.Fatal("atendeu chamada encerrada")
		}
		if a.log.count("atender") != 0 {
			t.Fatal("chamou Answer")
		}
	})
	t.Run("já em ligação", func(t *testing.T) {
		a := ringingHere(t)
		a.answer()
		if err := a.op(ipc.Request{Op: ipc.OpAnswerCall}); err == nil || err.Error() != errBusyCall.Error() {
			t.Fatalf("erro: %v", err)
		}
		if a.log.count("atender") != 1 {
			t.Fatal("atendeu duas vezes")
		}
	})
}

func TestAtendimentoQueFalha(t *testing.T) {
	const ringingLine = "📞 Chamada de voz recebida · atenda no celular"
	t.Run("áudio não abre: continua tocando e dá para tentar de novo", func(t *testing.T) {
		a := ringingHere(t)
		ok := a.callAudioFn
		a.callAudioFn = func(func(string)) (callMic, callSpeaker, error) { return nil, nil, errors.New("sem gst") }
		if err := a.op(ipc.Request{Op: ipc.OpAnswerCall}); err == nil {
			t.Fatal("sem erro")
		}
		if c := a.next(); c.State != ipc.CallRinging || !c.CanAnswer {
			t.Fatalf("evento: %+v", c)
		}
		if a.log.count("atender") != 0 || a.line() != ringingLine {
			t.Fatalf("linha %q, %q", a.line(), a.log.all())
		}
		a.callAudioFn = ok
		a.answer()
	})
	t.Run("a biblioteca não atende: continua tocando, só para o celular", func(t *testing.T) {
		a := ringingHere(t)
		a.engine.answerErr = errors.New("falhou")
		if err := a.op(ipc.Request{Op: ipc.OpAnswerCall}); err == nil {
			t.Fatal("sem erro")
		}
		if c := a.next(); c.State != ipc.CallRinging || c.CanAnswer {
			t.Fatalf("evento: %+v", c)
		}
		if a.audio.micOpen() || a.log.count("abrir microfone") != 0 || a.line() != ringingLine {
			t.Fatalf("linha %q, %q", a.line(), a.log.all())
		}
	})
	t.Run("microfone não abre: desliga", func(t *testing.T) {
		a := ringingHere(t)
		a.audio.startErr = errors.New("sem microfone")
		if err := a.op(ipc.Request{Op: ipc.OpAnswerCall}); err == nil {
			t.Fatal("sem erro")
		}
		a.ended(lineHere)
		if a.log.count("desligar") != 1 {
			t.Fatalf("%q", a.log.all())
		}
	})
	t.Run("o outro desiste durante o atendimento: o microfone não abre", func(t *testing.T) {
		a := ringingHere(t)
		a.engine.during = func() { terminate("").do(a.callDaemon) }
		if err := a.op(ipc.Request{Op: ipc.OpAnswerCall}); err == nil {
			t.Fatal("sem erro")
		}
		if a.audio.micOpen() || a.log.count("abrir microfone") != 0 || a.states() != "" {
			t.Fatalf("vivas %q, %q", a.states(), a.log.all())
		}
	})
}

func TestRecusarUsaABiblioteca(t *testing.T) {
	a := ringingHere(t)
	if err := a.op(ipc.Request{Op: ipc.OpRejectCall}); err != nil {
		t.Fatal(err)
	}
	a.expect(ipc.CallEnded)
	if a.log.count("recusar") != 1 || len(a.rejected) != 0 {
		t.Fatalf("biblioteca %q, whatsmeow %v", a.log.all(), a.rejected)
	}
	if got := a.line(); got != lineRejected {
		t.Fatalf("linha: %q", got)
	}
}

// A ligação não fica sem quem a desligue.
func TestDesligaQuandoQuemAtendeuSome(t *testing.T) {
	a := ringingHere(t)
	other, err := ipc.Dial(a.sock)
	if err != nil {
		t.Fatal(err)
	}
	a.answer()
	other.Close() // outra TUI fechar não mexe na ligação
	a.quiet(200 * time.Millisecond)
	if !a.audio.micOpen() {
		t.Fatal("desligou por causa de outra TUI")
	}
	a.cli.Close()
	waitUntil(t, "o microfone fechar", func() bool { return !a.audio.micOpen() })
	waitUntil(t, "o aviso de fim", func() bool { return a.log.count("desligar") == 1 })
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("esperando " + what)
		}
	}
}

func TestDaemonSaindoDesliga(t *testing.T) {
	a := ringingHere(t)
	a.answer()
	a.hangupAll()
	a.ended(lineHere)
	a.hangupAll() // sem ligação, nada
	if a.log.count("desligar") != 1 {
		t.Fatalf("%q", a.log.all())
	}
}

func TestDesconectadoPeloCelularDesliga(t *testing.T) {
	a := ringingHere(t)
	a.answer()
	old := logoutWait
	logoutWait = 10 * time.Millisecond
	t.Cleanup(func() { logoutWait = old })
	a.onLoggedOut(&events.LoggedOut{Reason: events.ConnectFailureLoggedOut})
	if a.audio.micOpen() || a.log.count("desligar") != 1 {
		t.Fatalf("%q", a.log.all())
	}
}

func TestSemAudioDoOutroLadoDesliga(t *testing.T) {
	if callSilenceLimit < 2*time.Minute {
		t.Fatalf("limite curto para pausas de uma ligação: %v", callSilenceLimit)
	}
	oldLimit, oldCheck := callSilenceLimit, callSilenceCheck
	callSilenceLimit, callSilenceCheck = 300*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { callSilenceLimit, callSilenceCheck = oldLimit, oldCheck })
	a := ringingHere(t)
	a.answer()
	for range 40 { // 800 ms com áudio chegando: segue
		a.audio.set(func() { a.audio.frames++ })
		time.Sleep(20 * time.Millisecond)
	}
	if !a.audio.micOpen() {
		t.Fatal("desligou com áudio chegando")
	}
	a.ended(lineHere + " · 0:01") // parou de chegar
}

func TestProblemaNoAudioApareceNaChamada(t *testing.T) {
	a := ringingHere(t)
	a.answer()
	var fail func(string)
	a.audio.set(func() { fail = a.audio.onFail })
	fail("o microfone parou")
	if c := a.next(); c.Note != "o microfone parou" || !c.Here {
		t.Fatalf("evento: %+v", c)
	}
}
