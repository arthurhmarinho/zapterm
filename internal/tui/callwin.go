package tui

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/daemonctl"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// RunCallWindow abre a janela compacta dedicada à ligação ativa (`zapterm call`).
func RunCallWindow() error {
	cli, _, err := daemonctl.Connect()
	if err != nil {
		return fmt.Errorf("conectando ao daemon: %w", err)
	}
	defer cli.Close()
	m := newCallWinModel(cli)
	p := tea.NewProgram(m)
	_, err = p.Run()
	return err
}

type callWinCallsMsg struct {
	calls []ipc.Call
	err   error
}

type callWinChatsMsg struct {
	chats []ipc.Chat
	err   error
}

type callWinEventMsg ipc.Frame
type callWinClosedMsg struct{}
type callWinTickMsg struct{}
type callWinErrMsg struct{ err error }

type cwButton struct {
	id    string
	label string
	x0    int
	x1    int
}

type callWinModel struct {
	cli    *ipc.Client
	w, h   int
	now    time.Time
	loaded bool
	has    bool
	call   ipc.Call
	frame  *ipc.CallFrame
	kitty  bool
	flash  string

	// Seletor inline "+ Pessoa".
	picking bool
	chats   []ipc.Chat
	query   string
	sel     int

	buttons []cwButton
}

func newCallWinModel(cli *ipc.Client) *callWinModel {
	term := strings.ToLower(os.Getenv("TERM"))
	kitty := strings.Contains(term, "kitty") || os.Getenv("KITTY_WINDOW_ID") != ""
	return &callWinModel{
		cli:   cli,
		w:     56,
		h:     24,
		now:   time.Now(),
		kitty: kitty,
	}
}

func (m *callWinModel) Init() tea.Cmd {
	return tea.Batch(
		m.loadCalls(),
		m.waitEvent(),
		m.tick(),
	)
}

func (m *callWinModel) loadCalls() tea.Cmd {
	cli := m.cli
	return func() tea.Msg {
		var out []ipc.Call
		err := cli.Call(ipc.Request{Op: ipc.OpCalls}, &out)
		return callWinCallsMsg{calls: out, err: err}
	}
}

func (m *callWinModel) loadChats() tea.Cmd {
	cli := m.cli
	return func() tea.Msg {
		var out []ipc.Chat
		err := cli.Call(ipc.Request{Op: ipc.OpChats}, &out)
		return callWinChatsMsg{chats: out, err: err}
	}
}

func (m *callWinModel) waitEvent() tea.Cmd {
	if m.cli == nil {
		return nil
	}
	ch := m.cli.Events()
	return func() tea.Msg {
		f, ok := <-ch
		if !ok {
			return callWinClosedMsg{}
		}
		return callWinEventMsg(f)
	}
}

func (m *callWinModel) tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return callWinTickMsg{} })
}

func (m *callWinModel) sendOp(req ipc.Request) tea.Cmd {
	cli := m.cli
	return func() tea.Msg {
		if err := cli.Call(req, nil); err != nil {
			return callWinErrMsg{err: err}
		}
		return nil
	}
}

func (m *callWinModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil

	case callWinTickMsg:
		m.now = time.Now()
		return m, m.tick()

	case callWinClosedMsg:
		return m, tea.Quit

	case callWinErrMsg:
		m.flash = msg.err.Error()
		return m, nil

	case callWinCallsMsg:
		m.loaded = true
		if msg.err != nil {
			return m, tea.Quit
		}
		for _, c := range msg.calls {
			if c.Here {
				m.call = c
				m.has = true
				return m, nil
			}
		}
		// Se nenhum evento trouxe ligação ativa aqui, encerra limpo.
		if !m.has {
			return m, tea.Quit
		}
		return m, nil

	case callWinChatsMsg:
		if msg.err != nil {
			m.flash = msg.err.Error()
			m.picking = false
			return m, nil
		}
		m.chats = nil
		for _, c := range msg.chats {
			if c.Kind == "dm" && !c.Blocked && c.JID != m.call.Chat {
				m.chats = append(m.chats, c)
			}
		}
		m.sel = 0
		return m, nil

	case callWinEventMsg:
		switch msg.Event {
		case ipc.EvCall:
			var c ipc.Call
			if json.Unmarshal(msg.Data, &c) == nil {
				if c.State == ipc.CallEnded && (!m.has || c.ID == m.call.ID || c.Msg == m.call.Msg) {
					return m, tea.Quit
				}
				if c.Here {
					m.call = c
					m.has = true
					m.loaded = true
					m.flash = ""
				}
			}
		case ipc.EvCallFrame:
			var f ipc.CallFrame
			if json.Unmarshal(msg.Data, &f) == nil && f.Path != "" {
				if !m.has || f.ID == m.call.ID || f.ID == "" {
					cp := f
					m.frame = &cp
				}
			}
		}
		return m, m.waitEvent()

	case tea.KeyPressMsg:
		return m.onKey(msg)

	case tea.MouseClickMsg:
		return m.onClick(msg)
	}
	return m, nil
}

func (m *callWinModel) filteredChats() []ipc.Chat {
	if m.query == "" {
		return m.chats
	}
	q := strings.ToLower(m.query)
	var out []ipc.Chat
	for _, c := range m.chats {
		if strings.Contains(strings.ToLower(c.Name), q) || strings.Contains(strings.ToLower(c.JID), q) {
			out = append(out, c)
		}
	}
	return out
}

func (m *callWinModel) onKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	if m.picking {
		switch s {
		case "esc":
			m.picking = false
			m.query = ""
			return m, nil
		case "up", "k":
			if m.sel > 0 {
				m.sel--
			}
			return m, nil
		case "down", "j":
			if list := m.filteredChats(); m.sel+1 < len(list) {
				m.sel++
			}
			return m, nil
		case "enter":
			list := m.filteredChats()
			if m.sel >= 0 && m.sel < len(list) {
				target := list[m.sel].JID
				m.picking = false
				m.query = ""
				m.flash = "convidando " + list[m.sel].Name + "…"
				return m, m.sendOp(ipc.Request{Op: ipc.OpCallAddParticipant, Chat: target})
			}
			return m, nil
		case "backspace":
			if len(m.query) > 0 {
				r := []rune(m.query)
				m.query = string(r[:len(r)-1])
				m.sel = 0
			}
			return m, nil
		default:
			if k.Text != "" {
				m.query += k.Text
				m.sel = 0
			}
			return m, nil
		}
	}

	switch s {
	case "q", "esc":
		// Fecha apenas a janela filha, sem desligar a ligação.
		return m, tea.Quit
	case "m", "alt+u":
		return m, m.toggleMute()
	case "v":
		return m, m.toggleVideo()
	case "a":
		return m, m.openPicker()
	case "b", "alt+b":
		return m, m.hangup()
	}
	return m, nil
}

func (m *callWinModel) toggleMute() tea.Cmd {
	on := "1"
	if m.call.Muted {
		on = "0"
	}
	return m.sendOp(ipc.Request{Op: ipc.OpMuteCall, Text: on})
}

func (m *callWinModel) toggleVideo() tea.Cmd {
	on := "1"
	if m.call.CameraOn {
		on = "0"
	}
	return m.sendOp(ipc.Request{Op: ipc.OpCallVideo, Text: on})
}

func (m *callWinModel) openPicker() tea.Cmd {
	m.picking = true
	m.query = ""
	m.sel = 0
	return m.loadChats()
}

func (m *callWinModel) hangup() tea.Cmd {
	return m.sendOp(ipc.Request{Op: ipc.OpHangupCall})
}

func (m *callWinModel) onClick(c tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if c.Button != tea.MouseLeft {
		return m, nil
	}
	// Botões ficam na penúltima linha ou última linha útil.
	barY := max(0, m.h-2)
	if c.Y != barY && c.Y != m.h-1 {
		return m, nil
	}
	for _, b := range m.buttons {
		if c.X >= b.x0 && c.X < b.x1 {
			switch b.id {
			case "mute":
				return m, m.toggleMute()
			case "camera":
				return m, m.toggleVideo()
			case "add":
				return m, m.openPicker()
			case "hangup":
				return m, m.hangup()
			}
		}
	}
	return m, nil
}

func (m *callWinModel) durationText() string {
	if m.call.Since == 0 {
		return "00:00"
	}
	secs := max(0, int(m.now.Sub(time.UnixMilli(m.call.Since)).Seconds()))
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func (m *callWinModel) buildButtons() ([]cwButton, string) {
	muteLabel := "Mutar"
	if m.call.Muted {
		muteLabel = "Som"
	}
	camLabel := "Câmera"
	if m.call.CameraOn {
		camLabel = "Cam on"
	}
	specs := []struct {
		id     string
		label  string
		bg     color.Color
		fg     color.Color
		strong bool
	}{
		{"mute", muteLabel, cOtherBorder, cText, false},
		{"camera", camLabel, cOtherBorder, cText, m.call.CameraOn},
		{"add", "+ Pessoa", cOtherBorder, cText, false},
		{"hangup", "Desligar", cDanger, cChipOnFg, true},
	}

	var parts []string
	var widths []int
	total := 0
	for i, sp := range specs {
		bg := sp.bg
		if sp.id == "mute" && m.call.Muted {
			bg = cDanger
		}
		if sp.id == "camera" && m.call.CameraOn {
			bg = cGreen
		}
		p := pill(" "+sp.label+" ", sp.fg, bg, cBgPanel, sp.strong)
		w := ansi.StringWidth(p)
		parts = append(parts, p)
		widths = append(widths, w)
		total += w
		if i > 0 {
			total++
		}
	}

	pad := max(0, (m.w-total)/2)
	x := pad
	btns := make([]cwButton, 0, len(specs))
	for i, sp := range specs {
		btns = append(btns, cwButton{id: sp.id, label: sp.label, x0: x, x1: x + widths[i]})
		x += widths[i] + 1
	}
	line := strings.Repeat(" ", pad) + strings.Join(parts, " ")
	return btns, line
}

func (m *callWinModel) renderKittyFrame(availW, availH int) string {
	cols := max(4, availW-2)
	rows := max(2, availH-2)
	b64 := base64.StdEncoding.EncodeToString([]byte(m.frame.Path))
	// ID fixo i=1: sobrescreve o quadro anterior in-place sem vazar memória no Kitty.
	seq := fmt.Sprintf("\x1b_Ga=T,U=1,f=100,t=f,i=1,c=%d,r=%d,q=2;%s\x1b\\", cols, rows, b64)
	info := fmt.Sprintf(" %s · %s ", oneLine(m.call.Name), m.durationText())
	return seq + "\n" + lipgloss.Place(m.w, max(1, availH), lipgloss.Center, lipgloss.Bottom, sText.Render(info))
}

func (m *callWinModel) renderVoiceCard(availH int) string {
	icon := icons.phone
	if m.call.Video {
		icon = icons.video
	}
	name := m.call.Name
	if name == "" {
		name = "Ligação"
	}
	lines := []string{
		sGreen.Bold(true).Render(icon),
		"",
		sText.Bold(true).Render(ansi.Truncate(oneLine(name), max(8, m.w-4), "…")),
		sText.Render(m.durationText()),
	}
	if len(m.call.Participants) > 1 {
		lines = append(lines, sText2.Render(strings.Join(m.call.Participants, ", ")))
	}
	var badges []string
	if m.call.Muted {
		badges = append(badges, fg(cDanger).Bold(true).Render("MUDO"))
	}
	if m.call.CameraOn {
		badges = append(badges, sGreen.Bold(true).Render("CÂMERA LIGADA"))
	}
	if len(badges) > 0 {
		lines = append(lines, "", strings.Join(badges, " · "))
	}
	if m.call.Note != "" {
		lines = append(lines, "", fg(cDanger).Render(ansi.Truncate(m.call.Note, max(8, m.w-4), "…")))
	}
	card := strings.Join(lines, "\n")
	return lipgloss.Place(m.w, max(1, availH), lipgloss.Center, lipgloss.Center, card)
}

func (m *callWinModel) renderPicker(availH int) string {
	list := m.filteredChats()
	lines := []string{
		sText.Bold(true).Render("Adicionar pessoa à ligação"),
		sText2.Render("Busca: " + m.query + "▏"),
		"",
	}
	maxItems := max(1, availH-5)
	if len(list) == 0 {
		lines = append(lines, sText2.Render("(nenhum contato)"))
	} else {
		start := 0
		if m.sel >= maxItems {
			start = m.sel - maxItems + 1
		}
		for i := start; i < len(list) && i < start+maxItems; i++ {
			prefix := "  "
			st := sText
			if i == m.sel {
				prefix = "> "
				st = sGreen.Bold(true)
			}
			lines = append(lines, st.Render(prefix+ansi.Truncate(oneLine(list[i].Name), max(8, m.w-6), "…")))
		}
	}
	lines = append(lines, "", sText2.Render("Enter convida · Esc cancela"))
	return lipgloss.Place(m.w, max(1, availH), lipgloss.Left, lipgloss.Top, strings.Join(lines, "\n"))
}

func (m *callWinModel) View() tea.View {
	btns, bar := m.buildButtons()
	m.buttons = btns

	availH := max(3, m.h-3)
	var body string
	switch {
	case m.picking:
		body = m.renderPicker(availH)
	case m.frame != nil && m.kitty:
		body = m.renderKittyFrame(m.w, availH)
	default:
		body = m.renderVoiceCard(availH)
	}

	status := ""
	if m.flash != "" {
		status = fg(cDanger).Render(ansi.Truncate(m.flash, max(8, m.w-2), "…"))
	} else {
		status = sText2.Render("m mutar · v câmera · a +pessoa · b desligar · q fechar")
	}

	content := body + "\n" + bar + "\n" + status
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
