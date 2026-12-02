package tui

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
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
	reqs     []ipc.Request // atender, desligar, mudo e recusar
}

func tuiComChamadas(t *testing.T, reply func() (any, error)) (*model, *daemonDeChamadas) {
	t.Helper()
	d := &daemonDeChamadas{}
	sock := filepath.Join(t.TempDir(), "d.sock")
	srv, err := ipc.Listen(sock, func(_ uint64, req ipc.Request) (any, error) {
		switch req.Op {
		case ipc.OpCalls:
			return reply()
		case ipc.OpRejectCall, ipc.OpAnswerCall, ipc.OpHangupCall, ipc.OpMuteCall, ipc.OpStartCall:
			d.mu.Lock()
			d.reqs = append(d.reqs, req)
			if req.Op == ipc.OpRejectCall {
				d.rejected = append(d.rejected, req)
			}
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

func answerable() ipc.Call {
	c := liveCall(ipc.CallRinging)
	c.CanAnswer, c.Name = true, "Fulana"
	return c
}

func ongoingHere() ipc.Call {
	c := liveCall(ipc.CallAnswered)
	c.Here, c.Name = true, "Fulana"
	return c
}

func footer(m *model) string { return ansi.Strip(m.viewFooter()) }

// press manda a tecla e roda o que ela pedir.
func press(m *model, key rune) tea.Cmd {
	return m.onKey(tea.KeyPressMsg{Code: key, Mod: tea.ModAlt})
}

func (d *daemonDeChamadas) ops() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, r := range d.reqs {
		out = append(out, strings.TrimSpace(r.Op+" "+r.Msg+" "+r.Text))
	}
	return out
}

// Sem CanAnswer (opção desligada), a tela e as teclas ficam como antes.
func TestSemAtendimentoNadaMuda(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	showLine(m, callLine("📞 Chamada de voz recebida · atenda no celular"))
	before := footer(m)
	callEvent(m, liveCall(ipc.CallRinging))
	if footer(m) != before || strings.Contains(ansi.Strip(m.vp.View()), "alt+l") {
		t.Fatalf("a tela mudou: %q", footer(m))
	}
	for _, k := range []string{"alt+l", "alt+b", "alt+u"} {
		if _, handled := m.keyCall(k); handled {
			t.Errorf("%s foi tomada sem chamada para atender", k)
		}
	}
	callEvent(m, liveCall(ipc.CallAnswered)) // atendida no celular
	if footer(m) != before || len(d.ops()) != 0 {
		t.Fatalf("rodapé %q, pedidos %v", footer(m), d.ops())
	}
}

func TestAtenderPelaTUI(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	showLine(m, callLine("📞 Chamada de voz recebida · atenda no celular"))
	callEvent(m, answerable())
	if got := footer(m); !strings.Contains(got, "Fulana está ligando") || !strings.Contains(got, "alt+l atende") {
		t.Fatalf("barra: %q", got)
	}
	line := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.vp.View()), "┃", " ")), " ")
	if !strings.Contains(line, "alt+l atende · ctrl+o recusa") {
		t.Fatalf("linha: %q", line)
	}
	// Atende de qualquer tela: aqui, com a ajuda aberta e outra conversa.
	m.help, m.active = true, ""
	cmd := press(m, 'l')
	if cmd == nil {
		t.Fatal("alt+l não fez nada")
	}
	cmd()
	if got := d.ops(); !slices.Equal(got, []string{"answer_call call-X"}) {
		t.Fatalf("pedidos: %v", got)
	}
}

func TestRecusarPelaBarra(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	callEvent(m, answerable())
	press(m, 'b')()
	if got := d.ops(); !slices.Equal(got, []string{"reject_call call-X"}) {
		t.Fatalf("pedidos: %v", got)
	}
}

func TestLigacaoNaTUI(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	callEvent(m, answerable())
	c := ongoingHere()
	c.Since = time.Now().Add(-65 * time.Second).UnixMilli()
	raw, _ := json.Marshal(c)
	if m.onEvent(ipc.Frame{Event: ipc.EvCall, Data: raw}) == nil || !m.callTicking {
		t.Fatal("a duração não vai se atualizar")
	}
	if got := footer(m); !strings.Contains(got, "em ligação com Fulana 1:05") || !strings.Contains(got, "alt+b desliga") || strings.Contains(got, "MUDO") {
		t.Fatalf("barra: %q", got)
	}
	press(m, 'u')()
	c.Muted = true
	callEvent(m, c)
	if got := footer(m); !strings.Contains(got, "MUDO") {
		t.Fatalf("barra: %q", got)
	}
	press(m, 'u')()
	if m.startRec() != nil || m.rec != nil {
		t.Fatal("gravou no meio da ligação")
	}
	// Outra chamada tocando não tira a ligação da barra.
	other := answerable()
	other.Msg, other.ID, other.Since = "call-Y", "Y", time.Now().UnixMilli()
	callEvent(m, other)
	press(m, 'b')()
	want := []string{"mute_call  1", "mute_call  0", "hangup_call"}
	if got := d.ops(); !slices.Equal(got, want) {
		t.Fatalf("pedidos: %q", got)
	}
	c.Note = "o microfone parou"
	callEvent(m, c)
	if got := footer(m); !strings.Contains(got, "o microfone parou") {
		t.Fatalf("barra: %q", got)
	}
	callEvent(m, liveCall(ipc.CallEnded))
	other.State = ipc.CallEnded
	callEvent(m, other)
	if strings.Contains(footer(m), "ligação com") {
		t.Fatalf("barra depois do fim: %q", footer(m))
	}
	m.Update(callTickMsg{})
	if m.callTicking {
		t.Fatal("o relógio continua sem ligação")
	}
}

func TestNaoAtendeGravando(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	callEvent(m, answerable())
	m.rec = &recording{}
	if cmd := press(m, 'l'); cmd != nil {
		cmd()
	}
	m.rec = nil
	if len(d.ops()) != 0 || !strings.Contains(m.flash, "gravação") {
		t.Fatalf("pedidos %v, aviso %q", d.ops(), m.flash)
	}
}

// ---------- ligar ----------

func header(m *model) string { return ansi.Strip(m.viewHeader(m.geom())) }

// clickCall clica onde o botão está desenhado.
func clickCall(t *testing.T, m *model) tea.Cmd {
	t.Helper()
	g := m.geom()
	line := strings.Split(header(m), "\n")[callButtonY]
	i := strings.Index(line, "ligar")
	if i < 0 {
		i = strings.Index(line, "confirmar")
	}
	if i < 0 {
		t.Fatalf("sem botão: %q", header(m))
	}
	x := g.chatX + ansi.StringWidth(line[:i]) + 2
	return m.onClick(tea.MouseClickMsg{X: x, Y: callButtonY, Button: tea.MouseLeft})
}

func TestSemAOpcaoNaoHaBotaoDeLigar(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	before := header(m)
	if strings.Contains(before, "ligar") {
		t.Fatalf("cabeçalho: %q", before)
	}
	if cmd := press(m, 't'); cmd != nil {
		cmd()
	}
	if len(d.ops()) != 0 {
		t.Fatalf("pedidos: %v", d.ops())
	}
	m.onStatus(ipc.Status{State: "online", CanCall: true})
	if !strings.Contains(header(m), "ligar") {
		t.Fatalf("cabeçalho: %q", header(m))
	}
	for _, line := range strings.Split(header(m), "\n") {
		if w := ansi.StringWidth(line); w != m.geom().chatW {
			t.Errorf("linha com %d colunas, quer %d: %q", w, m.geom().chatW, line)
		}
	}
	for name, chat := range map[string]ipc.Chat{
		"grupo":     {JID: "1@g.us", Kind: "group"},
		"canal":     {JID: "1@newsletter", Kind: "channel"},
		"bloqueado": {JID: callChat, Kind: "dm", Blocked: true},
	} {
		m.active, m.activeChat = chat.JID, chat
		if strings.Contains(header(m), "ligar") || m.askCall() != nil {
			t.Errorf("%s: tem botão", name)
		}
	}
}

// O botão é uma pílula sem emoji, e o clique pega de uma ponta à outra, com e
// sem Nerd Font.
func TestBotaoDeLigarDesenhoEClique(t *testing.T) {
	for _, plain := range []bool{false, true} {
		semIcones(t, plain)
		m, _ := tuiComChamadas(t, semChamadas)
		m.onStatus(ipc.Status{State: "online", CanCall: true})
		button := ansi.Strip(m.callButton())
		if strings.Contains(button, "📞") || strings.Contains(button, "[tel]") {
			t.Fatalf("plain=%v: botão %q", plain, button)
		}
		line := strings.Split(header(m), "\n")[callButtonY]
		i := strings.Index(line, button)
		if i < 0 {
			t.Fatalf("plain=%v: botão %q fora do cabeçalho: %q", plain, button, line)
		}
		first := m.geom().chatX + ansi.StringWidth(line[:i])
		for _, x := range []int{first, first + ansi.StringWidth(button) - 1} {
			m.callArmed = ""
			m.onClick(tea.MouseClickMsg{X: x, Y: callButtonY, Button: tea.MouseLeft})
			if !m.callIsArmed() {
				t.Errorf("plain=%v: clique em x=%d não pegou o botão", plain, x)
			}
		}
		for _, l := range strings.Split(header(m), "\n") {
			if w := ansi.StringWidth(l); w != m.geom().chatW {
				t.Errorf("plain=%v: linha com %d colunas, quer %d: %q", plain, w, m.geom().chatW, l)
			}
		}
	}
}

func TestLigarPedeConfirmacao(t *testing.T) {
	for name, act := range map[string]func(*testing.T, *model) tea.Cmd{
		"clique": clickCall,
		"alt+t":  func(_ *testing.T, m *model) tea.Cmd { return press(m, 't') },
	} {
		t.Run(name, func(t *testing.T) {
			m, d := tuiComChamadas(t, semChamadas)
			m.onStatus(ipc.Status{State: "online", CanCall: true})
			if cmd := act(t, m); cmd != nil {
				cmd()
			}
			if len(d.ops()) != 0 || !strings.Contains(header(m), "confirmar") || !strings.Contains(m.flash, "ligar para Fulana?") {
				t.Fatalf("o primeiro já ligou ou não avisou: %v %q %q", d.ops(), header(m), m.flash)
			}
			cmd := act(t, m)
			if cmd == nil {
				t.Fatal("o segundo não ligou")
			}
			cmd()
			if got := d.ops(); !slices.Equal(got, []string{"start_call"}) || d.reqs[0].Chat != callChat {
				t.Fatalf("pedidos: %v", got)
			}
		})
	}
}

func TestConfirmacaoDeLigarVence(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	m.onStatus(ipc.Status{State: "online", CanCall: true})
	m.askCall()
	m.callArmedAt = time.Now().Add(-callConfirm - time.Second)
	if m.askCall() != nil {
		t.Fatal("ligou com a confirmação vencida")
	}
	// Confirmar não vale para outra conversa.
	other := ipc.Chat{JID: "5511900000002@s.whatsapp.net", Name: "Outra", Kind: "dm"}
	m.active, m.activeChat = other.JID, other
	if m.askCall() != nil || len(d.ops()) != 0 {
		t.Fatalf("ligou para a outra: %v", d.ops())
	}
}

func TestBarraEnquantoChama(t *testing.T) {
	m, d := tuiComChamadas(t, semChamadas)
	m.onStatus(ipc.Status{State: "online", CanCall: true})
	c := ongoingHere()
	c.State, c.Outgoing = ipc.CallCalling, true
	callEvent(m, c)
	if got := footer(m); !strings.Contains(got, "ligando para Fulana…") || !strings.Contains(got, "alt+b cancela") {
		t.Fatalf("barra: %q", got)
	}
	if strings.Contains(header(m), "ligar") {
		t.Fatal("o botão continua durante a ligação")
	}
	press(m, 'b')()
	if got := d.ops(); !slices.Equal(got, []string{"hangup_call"}) {
		t.Fatalf("pedidos: %v", got)
	}
}
