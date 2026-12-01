package wa

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Desfecho das chamadas com os eventos de outros aparelhos nas ordens em que
// eles chegam de verdade.

const (
	lineAnswered = "📞 Chamada de voz · atendida no celular"
	lineRejected = "📞 Chamada de voz recusada"
	lineMissed   = "📞 Chamada de voz perdida"
)

type callStep struct {
	name string
	do   func(*callDaemon)
}

var (
	stepAccept = callStep{"CallAccept", func(d *callDaemon) {
		d.onEvent(&events.CallAccept{BasicCallMeta: meta(time.Now())})
		d.backdateAccept(3 * time.Second)
	}}
	stepReject = callStep{"CallReject", func(d *callDaemon) {
		d.onEvent(&events.CallReject{BasicCallMeta: meta(time.Now())})
	}}
	stepAcceptedElsewhere = terminate("accepted_elsewhere")
	stepRejectedElsewhere = terminate("rejected_elsewhere")
	stepRejectHere        = callStep{"recusa daqui", func(d *callDaemon) {
		if err := d.cli.Call(ipc.Request{Op: ipc.OpRejectCall, Chat: callerJID, Msg: "call-" + testCallID}, nil); err != nil {
			d.t.Fatal(err)
		}
	}}
)

func terminate(reason string) callStep {
	return callStep{"terminate " + reason, func(d *callDaemon) {
		d.onEvent(&events.CallTerminate{BasicCallMeta: meta(time.Now()), Reason: reason})
	}}
}

// backdateAccept faz o atendimento parecer antigo, para uma duração indevida
// aparecer na linha.
func (d *callDaemon) backdateAccept(by time.Duration) {
	callsMu.Lock()
	defer callsMu.Unlock()
	if lc := calls[testCallID]; lc != nil && !lc.accepted.IsZero() {
		lc.accepted = lc.accepted.Add(-by)
	}
}

func held(id string) bool {
	callsMu.Lock()
	defer callsMu.Unlock()
	return calls[id] != nil
}

const drainWait = 150 * time.Millisecond

// drain devolve os estados dos EvCall que ainda chegarem.
func (d *callDaemon) drain() []string {
	var out []string
	timeout := time.After(drainWait)
	for {
		select {
		case f := <-d.cli.Events():
			if f.Event == ipc.EvCall {
				s := string(f.Data)
				for _, st := range []string{ipc.CallRinging, ipc.CallAnswered, ipc.CallEnded} {
					if strings.Contains(s, `"state":"`+st+`"`) {
						out = append(out, st)
					}
				}
			}
		case <-timeout:
			return out
		}
	}
}

// play toca, roda os passos e confere a linha final: uma só na conversa, sem
// voltar a tocar e sem sobrar chamada tocando.
func play(t *testing.T, line string, steps ...callStep) *callDaemon {
	t.Helper()
	d := daemonComChamadas(t)
	d.offer(time.Now())
	d.expect(ipc.CallRinging)
	for _, s := range steps {
		s.do(d)
	}
	for _, state := range d.drain() {
		if state == ipc.CallRinging {
			t.Error("voltou a tocar")
		}
	}
	if got := d.line(); got != line {
		t.Errorf("linha: %q, quer %q", got, line)
	}
	msgs, err := d.st.Messages(callerJID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if strings.HasPrefix(m.ID, "call-") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d linhas de chamada", n)
	}
	if got := d.states(); strings.Contains(got, ipc.CallRinging) {
		t.Errorf("ainda toca: %q", got)
	}
	return d
}

func orders(t *testing.T, line string, sequences ...[]callStep) {
	t.Helper()
	for _, seq := range sequences {
		var names []string
		for _, s := range seq {
			names = append(names, s.name)
		}
		t.Run(strings.Join(names, " → "), func(t *testing.T) {
			if d := play(t, line, seq...); d.states() != "" {
				t.Errorf("chamada viva: %q", d.states())
			}
		})
	}
}

// accepted_elsewhere e CallAccept chegam um logo depois do outro, em qualquer
// ordem: atendida, sem duração, nunca perdida.
func TestAtendidaEmOutroAparelho(t *testing.T) {
	orders(t, lineAnswered,
		[]callStep{stepAcceptedElsewhere},
		[]callStep{stepAcceptedElsewhere, stepAccept},
		[]callStep{stepAccept, stepAcceptedElsewhere},
	)
}

func TestRecusadaEmOutroAparelhoPeloMotivo(t *testing.T) {
	orders(t, lineRejected,
		[]callStep{stepRejectedElsewhere},
		[]callStep{stepRejectedElsewhere, stepReject},
		[]callStep{stepReject, stepRejectedElsewhere},
	)
}

func TestOutrosMotivosComoAntes(t *testing.T) {
	orders(t, lineMissed,
		[]callStep{terminate("")},
		[]callStep{terminate("timeout")},
		[]callStep{terminate("timeout"), stepAccept}, // atendida depois do fim: não muda
	)
	// Fim comum de uma chamada atendida: com a duração.
	orders(t, lineAnswered+" · 0:03", []callStep{stepAccept, terminate("")})
	// Recusada em outro aparelho e depois um fim comum: continua recusada. Na
	// ordem inversa a chamada já acabou como perdida.
	orders(t, lineRejected, []callStep{stepReject, terminate("timeout")})
	orders(t, lineMissed, []callStep{terminate("timeout"), stepReject})
}

// Um aparelho recusa e outro atende segundos depois.
func TestRecusaDeForaCorrigidaPorAtendimento(t *testing.T) {
	orders(t, lineAnswered,
		[]callStep{stepReject, stepAcceptedElsewhere},
		[]callStep{stepAcceptedElsewhere, stepReject},
		[]callStep{stepReject, stepAcceptedElsewhere, stepAccept},
		[]callStep{stepReject, stepAccept, stepAcceptedElsewhere},
	)
	// Só o CallAccept: corrige, e a chamada segue atendida (sem o fim).
	for name, seq := range map[string][]callStep{
		"CallReject → CallAccept": {stepReject, stepAccept},
		"CallAccept → CallReject": {stepAccept, stepReject},
	} {
		t.Run(name, func(t *testing.T) {
			if d := play(t, lineAnswered, seq...); d.states() != "answered;" {
				t.Errorf("vivas: %q", d.states())
			}
		})
	}
}

// A recusa de fora vale na hora (linha e fim do toque), mas a chamada fica
// guardada para a correção.
func TestRecusaDeForaFicaGuardada(t *testing.T) {
	d := daemonComChamadas(t)
	d.offer(time.Now())
	d.expect(ipc.CallRinging)
	stepReject.do(d)
	d.expect(ipc.CallEnded)
	if d.line() != lineRejected || d.states() != "" {
		t.Fatalf("linha %q, vivas %q", d.line(), d.states())
	}
	if !held(testCallID) {
		t.Fatal("a chamada não ficou guardada")
	}
	stepAcceptedElsewhere.do(d)
	if d.line() != lineAnswered || held(testCallID) {
		t.Fatalf("linha %q, guardada %v", d.line(), held(testCallID))
	}
	if got := d.drain(); len(got) != 0 {
		t.Fatalf("a correção mandou eventos: %v", got)
	}
}

func TestGuardadaTemPrazo(t *testing.T) {
	if callHoldLimit <= 16*time.Second {
		t.Fatalf("guarda curta demais: %v", callHoldLimit)
	}
	old := callHoldLimit
	callHoldLimit = 200 * time.Millisecond
	t.Cleanup(func() { callHoldLimit = old })
	d := daemonComChamadas(t)
	d.offer(time.Now())
	stepReject.do(d)
	if !held(testCallID) {
		t.Fatal("não ficou guardada")
	}
	for deadline := time.Now().Add(3 * time.Second); held(testCallID); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("não saiu do mapa")
		}
	}
	stepAcceptedElsewhere.do(d) // tarde demais
	stepAccept.do(d)
	if got := d.line(); got != lineRejected {
		t.Fatalf("linha: %q", got)
	}
}

// A recusa feita aqui não é corrigida por nada que chegue depois, nem pelo
// que chega enquanto ela está indo.
func TestRecusaDaquiEDefinitiva(t *testing.T) {
	orders(t, lineRejected,
		[]callStep{stepRejectHere, stepAcceptedElsewhere, stepAccept},
		[]callStep{stepRejectHere, stepAccept, stepAcceptedElsewhere},
		[]callStep{stepRejectHere, stepReject, stepAccept},
	)
	for name, during := range map[string]callStep{"CallAccept durante o envio": stepAccept, "CallReject durante o envio": stepReject} {
		t.Run(name, func(t *testing.T) {
			d := daemonComChamadas(t)
			reject := d.rejectFn
			d.rejectFn = func(ctx context.Context, from types.JID, id string) error {
				during.do(d)
				return reject(ctx, from, id)
			}
			d.offer(time.Now())
			stepRejectHere.do(d)
			if d.line() != lineRejected || held(testCallID) {
				t.Fatalf("linha %q, guardada %v", d.line(), held(testCallID))
			}
		})
	}
}

func rejectFromNotification(d *callDaemon) { d.actionFromNotification(callerJID, "reject") }

func TestRecusarIgnoraExpiradasEEncerradas(t *testing.T) {
	cases := map[string]func(t *testing.T, d *callDaemon){
		"expirada no limite": func(t *testing.T, d *callDaemon) {
			setRingLimit(t, 100*time.Millisecond)
			d.offer(time.Now())
			d.expect(ipc.CallRinging)
			d.expect(ipc.CallEnded)
		},
		"oferta antiga": func(_ *testing.T, d *callDaemon) { d.offer(time.Now().Add(-5 * time.Minute)) },
		"recusada em outro aparelho": func(_ *testing.T, d *callDaemon) {
			d.offer(time.Now())
			stepReject.do(d)
		},
		"atendida": func(_ *testing.T, d *callDaemon) {
			d.offer(time.Now())
			stepAccept.do(d)
		},
		"terminada": func(_ *testing.T, d *callDaemon) {
			d.offer(time.Now())
			stepAcceptedElsewhere.do(d)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			d := daemonComChamadas(t)
			setup(t, d)
			line := d.line()
			err := d.cli.Call(ipc.Request{Op: ipc.OpRejectCall, Chat: callerJID}, nil)
			if err == nil || err.Error() != errNoCall.Error() {
				t.Errorf("ctrl+o: %v", err)
			}
			rejectFromNotification(d)
			if len(d.rejected) != 0 || d.line() != line {
				t.Errorf("recusou: %v, linha %q", d.rejected, d.line())
			}
		})
	}
}

// Duas tocando na mesma conversa: a notificação recusa a mais recente, seja
// qual for a ordem em que chegaram.
func TestRecusarEscolheAMaisRecente(t *testing.T) {
	for name, newerFirst := range map[string]bool{"antiga primeiro": false, "recente primeiro": true} {
		t.Run(name, func(t *testing.T) {
			// A lista é um mapa: repetir evita acertar por sorte.
			d := daemonComChamadas(t)
			for round := range 80 {
				now := time.Now()
				newer := fmt.Sprintf("RECENTE%d", round)
				offers := []struct {
					id string
					at time.Time
				}{{fmt.Sprintf("ANTIGA%d", round), now.Add(-30 * time.Second)}, {newer, now}}
				if newerFirst {
					offers[0], offers[1] = offers[1], offers[0]
				}
				for _, o := range offers {
					m := meta(o.at)
					m.CallID = o.id
					d.onEvent(&events.CallOffer{BasicCallMeta: m})
				}
				d.rejected = nil
				rejectFromNotification(d)
				if len(d.rejected) != 1 || d.rejected[0] != callerJID+" "+newer {
					t.Fatalf("rodada %d: recusou %v", round, d.rejected)
				}
				forgetAllCalls()
				for len(d.cli.Events()) > 0 { // a fila da TUI de teste não pode encher
					<-d.cli.Events()
				}
			}
		})
	}
}

func forgetAllCalls() {
	callsMu.Lock()
	defer callsMu.Unlock()
	for _, lc := range calls {
		lc.stopTimer()
	}
	clear(calls)
}
