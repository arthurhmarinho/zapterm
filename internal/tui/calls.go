package tui

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/config"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/wa"
)

// launchCallWindow abre a janela dedicada `zapterm call` desacoplada da TUI principal.
// Substituível em testes para nunca abrir uma janela real.
var launchCallWindow = func() error {
	cfg, _ := config.Load()
	argv, err := wa.CallTerminalArgv(cfg)
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func openCallWindow() {
	fn := launchCallWindow
	go func() { _ = fn() }()
}

// O daemon diz quais chamadas estão vivas: a TUI pede a lista ao conectar
// (OpCalls) e depois acompanha cada mudança (EvCall). Quem decide que um toque
// acabou, inclusive pelo limite de tempo, é o daemon.

type callsMsg struct {
	cli   *ipc.Client
	calls []ipc.Call
}

// loadCalls pede as chamadas vivas. Sem resposta (daemon que não conhece
// "calls", ou sem sessão), não há erro na tela: ficam só os eventos.
func (m *model) loadCalls() tea.Cmd {
	m.forgetCalls()
	cli := m.cli
	return func() tea.Msg {
		var out []ipc.Call
		if err := cli.Call(ipc.Request{Op: ipc.OpCalls}, &out); err != nil {
			return nil
		}
		return callsMsg{cli, out}
	}
}

func (m *model) forgetCalls() {
	m.liveCalls, m.endedCalls = map[string]ipc.Call{}, map[string]bool{}
}

// onCalls junta a resposta com os eventos que chegaram enquanto ela vinha;
// eles valem mais que ela.
func (m *model) onCalls(msg callsMsg) {
	if msg.cli != m.cli {
		return
	}
	for _, c := range msg.calls {
		if _, ok := m.liveCalls[c.Msg]; !ok && !m.endedCalls[c.Msg] {
			m.setCall(c)
		}
	}
	m.rerenderKeepingPlace()
}

func (m *model) onCallEvent(data json.RawMessage) {
	var c ipc.Call
	if json.Unmarshal(data, &c) != nil || c.Msg == "" {
		return
	}
	m.setCall(c)
	if c.Chat == m.active {
		m.rerenderKeepingPlace()
	}
}

func (m *model) setCall(c ipc.Call) {
	if m.liveCalls == nil {
		m.forgetCalls()
	}
	if c.State == ipc.CallEnded {
		delete(m.liveCalls, c.Msg)
		m.endedCalls[c.Msg] = true
		return
	}
	delete(m.endedCalls, c.Msg)
	m.liveCalls[c.Msg] = c
}

// ---------- atender aqui ----------
//
// Com [calls] answer no daemon, a chamada vem com CanAnswer (tocando) ou Here
// (atendida aqui). Sem isso nada abaixo aparece e as teclas seguem como
// sempre.

type callTickMsg struct{}

// ---------- ligar ----------

// callConfirm: ligar chama uma pessoa de verdade, então pede um segundo
// clique (ou atalho) dentro deste prazo.
const callConfirm = 5 * time.Second

// canCallChat: a conversa aberta é de uma pessoa para quem dá para ligar.
func (m *model) canCallChat() bool {
	c := m.activeChat
	return m.canCall && m.active != "" && c.Kind == "dm" && !c.Blocked &&
		(m.me == "" || c.JID != m.me) && !m.inCall()
}

// callButton é o botão de voz no cabeçalho ("" = não há): uma pílula discreta, que
// fica vermelha enquanto espera a confirmação.
func (m *model) callButton() string {
	switch {
	case !m.canCallChat():
		return ""
	case m.callIsArmed():
		return pill(callLabel("confirmar?"), cChipOnFg, cDanger, cBgPanel, true)
	}
	return pill(callLabel("ligar"), cText, cOtherBorder, cBgPanel, false)
}

// callVideoButton é o botão de vídeo no cabeçalho ("" = não há).
func (m *model) callVideoButton() string {
	switch {
	case !m.canCallChat():
		return ""
	case m.callIsArmedVideo():
		return pill(callVideoLabel("confirmar?"), cChipOnFg, cDanger, cBgPanel, true)
	}
	return pill(callVideoLabel("vídeo"), cText, cOtherBorder, cBgPanel, false)
}

// callButtons junta as pílulas de vídeo e voz no cabeçalho.
func (m *model) callButtons() string {
	if !m.canCallChat() {
		return ""
	}
	return m.callVideoButton() + " " + m.callButton()
}

// callLabel é o miolo do botão de voz. Sem Nerd Font vai só a palavra: "[tel]"
// dentro do botão só atrapalharia.
func callLabel(word string) string {
	if icons.pillL == "" {
		return word
	}
	return " " + icons.phone + "  " + word + " "
}

// callVideoLabel é o miolo do botão de vídeo.
func callVideoLabel(word string) string {
	if icons.pillL == "" {
		return word
	}
	return " " + icons.video + "  " + word + " "
}

// callMark abre o texto da barra de chamada.
func callMark() string { return icons.phone + "  " }

func (m *model) callIsArmed() bool {
	return m.callArmed != "" && !m.callArmedVideo && m.callArmed == m.active && time.Since(m.callArmedAt) < callConfirm
}

func (m *model) callIsArmedVideo() bool {
	return m.callArmed != "" && m.callArmedVideo && m.callArmed == m.active && time.Since(m.callArmedAt) < callConfirm
}

// askCall é o clique no botão de voz: o primeiro pede confirmação, o segundo liga.
func (m *model) askCall() tea.Cmd {
	if !m.canCallChat() {
		return nil
	}
	if m.rec != nil || m.recReview != nil {
		m.setFlash("termine a gravação antes de ligar")
		return nil
	}
	if !m.callIsArmed() {
		m.callArmed, m.callArmedAt, m.callArmedVideo = m.active, time.Now(), false
		m.setFlash("ligar para " + oneLine(m.activeChat.Name) + "? clique de novo no botão ou use " + keyFor("call_start"))
		return nil
	}
	m.callArmed, m.callArmedVideo, m.flash = "", false, ""
	if m.play != nil {
		m.stopPlay()
		m.rerenderKeepingPlace()
	}
	openCallWindow()
	return m.callOp(ipc.Request{Op: ipc.OpStartCall, Chat: m.active}, "use fone: não há cancelamento de eco")
}

// askVideoCall é o clique no botão de vídeo: o primeiro pede confirmação, o segundo liga.
func (m *model) askVideoCall() tea.Cmd {
	if !m.canCallChat() {
		return nil
	}
	if m.rec != nil || m.recReview != nil {
		m.setFlash("termine a gravação antes de ligar")
		return nil
	}
	if !m.callIsArmedVideo() {
		m.callArmed, m.callArmedAt, m.callArmedVideo = m.active, time.Now(), true
		m.setFlash("ligar por vídeo para " + oneLine(m.activeChat.Name) + "? clique de novo em vídeo ou use alt+shift+t")
		return nil
	}
	m.callArmed, m.callArmedVideo, m.flash = "", false, ""
	if m.play != nil {
		m.stopPlay()
		m.rerenderKeepingPlace()
	}
	openCallWindow()
	return m.callOp(ipc.Request{Op: ipc.OpStartCall, Chat: m.active, Text: "video"}, "use fone: não há cancelamento de eco")
}

// barCall é a chamada da barra de baixo: a ligação daqui ou, sem ela, a mais
// recente das que dá para atender.
func (m *model) barCall() (ipc.Call, bool) {
	var best ipc.Call
	found := false
	for _, c := range m.liveCalls {
		if c.Here {
			return c, true
		}
		if c.CanAnswer && (!found || c.Since > best.Since || c.Since == best.Since && c.Msg > best.Msg) {
			best, found = c, true
		}
	}
	return best, found
}

func (m *model) inCall() bool {
	c, ok := m.barCall()
	return ok && c.Here
}

// keyCall trata os atalhos da chamada, de qualquer tela. handled false: a
// tecla segue o caminho normal (sem chamada, ou outra tecla).
func (m *model) keyCall(s string) (tea.Cmd, bool) {
	c, ok := m.barCall()
	if !ok {
		return nil, false
	}
	switch {
	case s == "alt+l" && !c.Here:
		if m.rec != nil || m.recReview != nil {
			m.setFlash("termine a gravação antes de atender")
			return nil, true
		}
		if m.play != nil {
			m.stopPlay()
			m.rerenderKeepingPlace()
		}
		m.setFlash("atendendo…")
		openCallWindow()
		return m.callOp(ipc.Request{Op: ipc.OpAnswerCall, Chat: c.Chat, Msg: c.Msg}, "use fone: não há cancelamento de eco"), true
	case s == "alt+b" && c.Here:
		return m.callOp(ipc.Request{Op: ipc.OpHangupCall}, "ligação encerrada"), true
	case s == "alt+b":
		return m.callOp(ipc.Request{Op: ipc.OpRejectCall, Chat: c.Chat, Msg: c.Msg}, "chamada recusada"), true
	case s == "alt+u" && c.Here:
		on := "1"
		if c.Muted {
			on = "0"
		}
		return m.call(ipc.Request{Op: ipc.OpMuteCall, Text: on}, nil, nil), true
	}
	return nil, false
}

func (m *model) callOp(req ipc.Request, done string) tea.Cmd {
	return m.call(req, nil, func() tea.Msg { return flashMsg(done) })
}

// tickCall redesenha a cada segundo enquanto há ligação, para a duração.
func (m *model) tickCall() tea.Cmd {
	if m.callTicking || !m.inCall() {
		return nil
	}
	m.callTicking = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return callTickMsg{} })
}

// callBar é o texto da chamada no lugar das dicas de baixo ("" = não há).
func (m *model) callBar(now time.Time) string {
	c, ok := m.barCall()
	if !ok {
		return ""
	}
	name := ansi.Truncate(c.Name, 24, "…")
	if c.Here && c.State == ipc.CallCalling {
		return sGreen.Bold(true).Render(callMark()+"ligando para "+name+"…") + sText.Render(" · "+keyFor("call_hangup")+" cancela")
	}
	if !c.Here {
		return sGreen.Bold(true).Render(callMark()+name+" está ligando") + sText.Render(
			" · "+keyFor("call_answer")+" atende · "+keyFor("call_hangup")+" recusa")
	}
	secs := max(0, int(now.Sub(time.UnixMilli(c.Since)).Seconds()))
	mute, state := " muta", ""
	if c.Muted {
		mute, state = " volta o som", fg(cDanger).Bold(true).Render(" · MUDO")
	}
	bar := sGreen.Bold(true).Render(callMark()+fmt.Sprintf("em ligação com %s %d:%02d", name, secs/60, secs%60)) + state
	if c.Note != "" {
		return bar + fg(cDanger).Render(" · "+c.Note) + sText.Render(" · "+keyFor("call_hangup")+" desliga")
	}
	return bar + sText.Render(" · "+keyFor("call_hangup")+" desliga · "+keyFor("call_mute")+mute)
}

// isRingingCall: a linha é de uma chamada que está tocando agora.
func isRingingCall(m ipc.Message, calls map[string]ipc.Call) bool {
	c, ok := calls[m.ID]
	return ok && c.Chat == m.Chat && c.State == ipc.CallRinging
}
