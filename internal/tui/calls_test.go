package tui

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

const callChat = "5511900000001@s.whatsapp.net"

func callLine(text string) ipc.Message {
	return ipc.Message{ID: "call-X", Chat: callChat, Sender: callChat, Kind: "other", Text: text,
		TS: time.Now().UnixMilli()}
}

func liveCall(state string) ipc.Call {
	return ipc.Call{ID: "X", Chat: callChat, Msg: "call-X", State: state, Since: time.Now().UnixMilli()}
}

// daemonDeChamadas responde "calls" com o que reply devolver e guarda os
// pedidos de recusa.
type daemonDeChamadas struct {
	srv      *ipc.Server
	mu       sync.Mutex
	rejected []ipc.Request
}

func tuiComChamadas(t *testing.T, reply func() (any, error)) (*model, *daemonDeChamadas) {
	t.Helper()
	d := &daemonDeChamadas{}
	sock := filepath.Join(t.TempDir(), "d.sock")
	srv, err := ipc.Listen(sock, func(_ uint64, req ipc.Request) (any, error) {
		switch req.Op {
		case ipc.OpCalls:
			return reply()
		case ipc.OpRejectCall:
			d.mu.Lock()
			d.rejected = append(d.rejected, req)
			d.mu.Unlock()
		case ipc.OpStatus:
			return ipc.Status{State: "online"}, nil
		}
		return nil, nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.srv = srv
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	c := ipc.Chat{JID: callChat, Name: "Fulana", Kind: "dm", LastStatus: -1}
	m.chats, m.active, m.activeChat, m.focus = []ipc.Chat{c}, callChat, c, paneChat
	m.layout()
	return m, d
}

func semChamadas() (any, error) { return []ipc.Call{}, nil }

func showLine(m *model, msg ipc.Message) {
	m.msgs, m.msgsLoaded = []ipc.Message{msg}, true
	m.refreshMessages(true)
}

func callEvent(m *model, c ipc.Call) {
	raw, _ := json.Marshal(c)
	m.onEvent(ipc.Frame{Event: ipc.EvCall, Data: raw})
}

// toca: a conversa na tela oferece recusar.
func toca(m *model) bool {
	// A dica pode quebrar de linha dentro do balão.
	text := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.vp.View()), "┃", " ")), " ")
	return strings.Contains(text, "ctrl+o recusa")
}

func TestTextoSemChamadaVivaNaoToca(t *testing.T) {
	m, _ := tuiComChamadas(t, semChamadas)
	line := callLine("📞 Chamada de voz recebida · atenda no celular")
	showLine(m, line)
	if toca(m) || isRingingCall(line, m.liveCalls) {
		t.Fatalf("sem chamada viva, o texto não toca:\n%s", ansi.Strip(m.vp.View()))
	}
}

func TestChamadaVivaTocaComQualquerTexto(t *testing.T) {
	m, _ := tuiComChamadas(t, semChamadas)
	line := callLine("outro texto")
	showLine(m, line)
	callEvent(m, liveCall(ipc.CallRinging))
	if !toca(m) || !isRingingCall(line, m.liveCalls) {
		t.Fatalf("a chamada viva devia tocar:\n%s", ansi.Strip(m.vp.View()))
	}
	other := line
	other.Chat = "5511900000002@s.whatsapp.net"
	if isRingingCall(other, m.liveCalls) {
		t.Fatal("a linha é de outra conversa")
	}
}

// Atendida, recusada, terminada e vencida chegam como eventos do daemon.
func TestChamadaParaDeTocar(t *testing.T) {
	for name, state := range map[string]string{
		"atendida":                      ipc.CallAnswered,
		"recusada, terminada ou venceu": ipc.CallEnded,
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := tuiComChamadas(t, semChamadas)
			showLine(m, callLine("📞 Chamada de voz recebida · atenda no celular"))
			callEvent(m, liveCall(ipc.CallRinging))
			if !toca(m) {
				t.Fatal("devia tocar")
			}
			callEvent(m, liveCall(state))
			if toca(m) {
				t.Fatalf("continua tocando:\n%s", ansi.Strip(m.vp.View()))
			}
		})
	}
}

func TestTUIAbertaNoMeioDoToque(t *testing.T) {
	m, _ := tuiComChamadas(t, func() (any, error) { return []ipc.Call{liveCall(ipc.CallRinging)}, nil })
	rodar(m, m.Init())
	showLine(m, callLine("📞 Chamada de voz recebida · atenda no celular"))
	if !toca(m) {
		t.Fatalf("a chamada de \"calls\" não apareceu:\n%s", ansi.Strip(m.vp.View()))
	}
}

func TestReconexaoPedeAsChamadas(t *testing.T) {
	var mu sync.Mutex
	live := []ipc.Call{liveCall(ipc.CallRinging)}
	m, _ := tuiComChamadas(t, func() (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return live, nil
	})
	rodar(m, m.loadCalls())
	if len(m.liveCalls) != 1 {
		t.Fatalf("chamadas: %+v", m.liveCalls)
	}
	// Daemon caiu: nada fica tocando.
	m.Update(goneMsg{m.cli})
	if len(m.liveCalls) != 0 {
		t.Fatal("continua tocando sem daemon")
	}
	rodar(m, m.reloadAll())
	if len(m.liveCalls) != 1 {
		t.Fatal("reconectar não pediu as chamadas")
	}
	mu.Lock()
	live = nil // acabou enquanto a TUI não ouvia
	mu.Unlock()
	rodar(m, m.reloadAll())
	if len(m.liveCalls) != 0 {
		t.Fatalf("sobrou chamada antiga: %+v", m.liveCalls)
	}
}

func TestRespostaAtrasadaDeCallsNaoVoltaAChamada(t *testing.T) {
	m, _ := tuiComChamadas(t, semChamadas)
	showLine(m, callLine("x"))
	m.loadCalls() // pedido a caminho
	callEvent(m, liveCall(ipc.CallEnded))
	m.Update(callsMsg{m.cli, []ipc.Call{liveCall(ipc.CallRinging)}})
	if toca(m) {
		t.Fatal("a resposta antiga trouxe de volta uma chamada que acabou")
	}
	m.loadCalls()
	callEvent(m, liveCall(ipc.CallAnswered))
	m.Update(callsMsg{m.cli, []ipc.Call{liveCall(ipc.CallRinging)}})
	if toca(m) || m.liveCalls["call-X"].State != ipc.CallAnswered {
		t.Fatalf("o evento vale mais que a resposta: %+v", m.liveCalls)
	}
}

func TestDaemonSemCallsNaoMostraErro(t *testing.T) {
	m, _ := tuiComChamadas(t, func() (any, error) { return nil, errors.New(`operação desconhecida: "calls"`) })
	if msg := m.loadCalls()(); msg != nil {
		t.Fatalf("o erro de \"calls\" virou mensagem: %#v", msg)
	}
	rodar(m, m.Init())
	rodar(m, m.reloadAll())
	if strings.Contains(m.flash, "calls") || strings.Contains(ansi.Strip(m.View().Content), "operação desconhecida") {
		t.Fatalf("erro na tela: %q", m.flash)
	}
}

func TestCtrlORecusaAChamadaTocando(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	showLine(m, callLine("📞 Chamada de voz recebida · atenda no celular"))
	callEvent(m, liveCall(ipc.CallRinging))
	cmd := m.openMedia(0)
	if cmd == nil {
		t.Fatal("ctrl+o não fez nada")
	}
	if got, ok := cmd().(flashMsg); !ok || got != "chamada recusada" {
		t.Fatalf("resposta: %#v", got)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.rejected) != 1 || d.rejected[0].Chat != callChat || d.rejected[0].Msg != "call-X" {
		t.Fatalf("pedido de recusa: %+v", d.rejected)
	}
}
