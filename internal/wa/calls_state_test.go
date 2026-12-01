package wa

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

const (
	callerJID  = "5511900000009@s.whatsapp.net"
	testCallID = "CHAMADA1"
)

type callDaemon struct {
	*Daemon
	t        *testing.T
	cli      *ipc.Client
	sock     string
	rejected []string // "quem call-id" de cada RejectCall
}

// daemonComChamadas: daemon pareado, sem rede, com uma TUI ligada ao socket.
func daemonComChamadas(t *testing.T) *callDaemon {
	t.Helper()
	d, _ := daemonPareado(t)
	cd := &callDaemon{Daemon: d, t: t}
	// Nenhum teste abre o microfone nem toca som.
	d.callAudioFn = func(func(string)) (callMic, callSpeaker, error) {
		return nil, nil, errors.New("teste sem áudio")
	}
	d.rejectFn = func(_ context.Context, from types.JID, id string) error {
		cd.rejected = append(cd.rejected, from.String()+" "+id)
		return nil
	}
	sock := filepath.Join(t.TempDir(), "c.sock")
	srv, err := ipc.Listen(sock, d.handle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.srv, cd.sock = srv, sock
	srv.OnClose = d.hangupFrom // como no Run, antes do Serve
	go srv.Serve()
	if cd.cli, err = ipc.Dial(sock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		callsMu.Lock()
		for _, lc := range calls {
			lc.stopTimer()
			if lc.session != nil {
				lc.session.release()
			}
		}
		clear(calls)
		callsMu.Unlock()
		cd.cli.Close()
		srv.Close()
	})
	cd.live() // com a resposta, a conexão já recebe os eventos
	return cd
}

func meta(from time.Time) types.BasicCallMeta {
	jid, _ := types.ParseJID(callerJID)
	return types.BasicCallMeta{From: jid, CallCreator: jid, CallID: testCallID, Timestamp: from}
}

func (d *callDaemon) offer(at time.Time) {
	d.onEvent(&events.CallOffer{BasicCallMeta: meta(at)})
}

// next é o próximo EvCall que chega à TUI.
func (d *callDaemon) next() ipc.Call {
	d.t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case f := <-d.cli.Events():
			if f.Event != ipc.EvCall {
				continue
			}
			var c ipc.Call
			if err := json.Unmarshal(f.Data, &c); err != nil {
				d.t.Fatal(err)
			}
			return c
		case <-timeout:
			d.t.Fatal("o evento da chamada não chegou")
		}
	}
}

func (d *callDaemon) expect(state string) {
	d.t.Helper()
	c := d.next()
	if c.State != state || c.ID != testCallID || c.Chat != callerJID || c.Msg != "call-"+testCallID || c.Since == 0 {
		d.t.Fatalf("evento %+v, quer %q", c, state)
	}
}

// quiet: nenhum EvCall em wait.
func (d *callDaemon) quiet(wait time.Duration) {
	d.t.Helper()
	timeout := time.After(wait)
	for {
		select {
		case f := <-d.cli.Events():
			if f.Event == ipc.EvCall {
				d.t.Fatalf("evento inesperado: %s", f.Data)
			}
		case <-timeout:
			return
		}
	}
}

func (d *callDaemon) live() []ipc.Call {
	d.t.Helper()
	var out []ipc.Call
	if err := d.cli.Call(ipc.Request{Op: ipc.OpCalls}, &out); err != nil {
		d.t.Fatal(err)
	}
	if out == nil {
		d.t.Fatal(`"calls" devolveu nulo, não lista`)
	}
	return out
}

func (d *callDaemon) states() string {
	d.t.Helper()
	s := ""
	for _, c := range d.live() {
		s += c.State + ";"
	}
	return s
}

func (d *callDaemon) line() string {
	d.t.Helper()
	m, _, err := d.st.Message(callerJID, "call-"+testCallID)
	if err != nil {
		d.t.Fatal(err)
	}
	return m.Text
}

func setRingLimit(t *testing.T, limit time.Duration) {
	old := callRingLimit
	callRingLimit = limit
	t.Cleanup(func() { callRingLimit = old })
}

func TestEstadoDaChamadaNoIPC(t *testing.T) {
	d := daemonComChamadas(t)
	d.offer(time.Now())
	d.expect(ipc.CallRinging)
	if got := d.states(); got != "ringing;" {
		t.Fatalf("vivas: %q", got)
	}
	d.onEvent(&events.CallAccept{BasicCallMeta: meta(time.Now())})
	d.expect(ipc.CallAnswered)
	if got := d.states(); got != "answered;" {
		t.Fatalf("vivas: %q", got)
	}
	d.onEvent(&events.CallTerminate{BasicCallMeta: meta(time.Now())})
	d.expect(ipc.CallEnded)
	if got := d.states(); got != "" {
		t.Fatalf("vivas: %q", got)
	}
	if got := d.line(); got != "📞 Chamada de voz · atendida no celular" {
		t.Fatalf("linha: %q", got)
	}
}

func TestChamadaPerdidaERecusadaEmOutroAparelho(t *testing.T) {
	for name, c := range map[string]struct {
		event any
		line  string
	}{
		"perdida":  {&events.CallTerminate{BasicCallMeta: meta(time.Now())}, "📞 Chamada de voz perdida"},
		"recusada": {&events.CallReject{BasicCallMeta: meta(time.Now())}, "📞 Chamada de voz recusada"},
	} {
		t.Run(name, func(t *testing.T) {
			d := daemonComChamadas(t)
			d.offer(time.Now())
			d.expect(ipc.CallRinging)
			d.onEvent(c.event)
			d.expect(ipc.CallEnded)
			if got := d.states(); got != "" || d.line() != c.line {
				t.Fatalf("vivas %q, linha %q", got, d.line())
			}
		})
	}
}

func TestRecusarContinuaFuncionando(t *testing.T) {
	for name, reject := range map[string]func(*callDaemon){
		"ctrl+o": func(d *callDaemon) {
			if err := d.cli.Call(ipc.Request{Op: ipc.OpRejectCall, Chat: callerJID, Msg: "call-" + testCallID}, nil); err != nil {
				d.t.Fatal(err)
			}
		},
		"notificação": func(d *callDaemon) { d.actionFromNotification(callerJID, "reject") },
	} {
		t.Run(name, func(t *testing.T) {
			d := daemonComChamadas(t)
			d.offer(time.Now())
			d.expect(ipc.CallRinging)
			reject(d)
			d.expect(ipc.CallEnded)
			if len(d.rejected) != 1 || d.rejected[0] != callerJID+" "+testCallID {
				t.Fatalf("recusas: %v", d.rejected)
			}
			if got := d.states(); got != "" || d.line() != "📞 Chamada de voz recusada" {
				t.Fatalf("vivas %q, linha %q", got, d.line())
			}
		})
	}
}

// Sem CallTerminate, o toque acaba no limite. A linha não muda, e o fim que
// chegar depois ainda a marca.
func TestToqueVenceNoLimite(t *testing.T) {
	if callRingLimit != 2*time.Minute {
		t.Fatalf("limite do toque: %v", callRingLimit)
	}
	setRingLimit(t, 300*time.Millisecond)
	d := daemonComChamadas(t)
	d.offer(time.Now())
	d.expect(ipc.CallRinging)
	d.expect(ipc.CallEnded)
	if got := d.states(); got != "" {
		t.Fatalf("continua viva: %q", got)
	}
	if got := d.line(); got != "📞 Chamada de voz recebida · atenda no celular" {
		t.Fatalf("o limite mudou a linha: %q", got)
	}
	d.onEvent(&events.CallTerminate{BasicCallMeta: meta(time.Now())})
	if got := d.line(); got != "📞 Chamada de voz perdida" {
		t.Fatalf("o fim atrasado não marcou a linha: %q", got)
	}
}

func TestOfertaAntigaNaoToca(t *testing.T) {
	d := daemonComChamadas(t)
	d.offer(time.Now().Add(-5 * time.Minute)) // chegou ao reconectar
	d.quiet(200 * time.Millisecond)
	if got := d.states(); got != "" {
		t.Fatalf("vivas: %q", got)
	}
	d.onEvent(&events.CallTerminate{BasicCallMeta: meta(time.Now())})
	if got := d.line(); got != "📞 Chamada de voz perdida" {
		t.Fatalf("linha: %q", got)
	}
}

func TestAtendidaNaoVenceNoLimite(t *testing.T) {
	setRingLimit(t, 300*time.Millisecond)
	d := daemonComChamadas(t)
	d.offer(time.Now())
	d.expect(ipc.CallRinging)
	d.onEvent(&events.CallAccept{BasicCallMeta: meta(time.Now())})
	d.expect(ipc.CallAnswered)
	d.quiet(500 * time.Millisecond)
	if got := d.states(); got != "answered;" {
		t.Fatalf("vivas: %q", got)
	}
}
