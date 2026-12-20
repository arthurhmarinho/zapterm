package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// terminalComms lista os nomes reais de processo (/proc/<pid>/comm) dos
// terminais Linux suportados ao buscar o terminal hospedeiro da TUI.
var terminalComms = map[string]bool{
	"kitty":                 true,
	"ghostty":               true,
	"wezterm-gui":           true,
	"foot":                  true,
	"alacritty":             true,
	"konsole":               true,
	"gnome-terminal-server": true,
	"ptyxis":                true,
	"xfce4-terminal":        true,
	"tilix":                 true,
	"mate-terminal":         true,
	"terminator":            true,
	"xterm":                 true,
	"urxvt":                 true,
	"st":                    true,
}

// openRequested abre o chat pedido pelo clique na notificação e traz a
// janela do terminal desta TUI para frente.
func (m *model) openRequested(jid string) {
	if jid == "" {
		focusOwnWindow() // clique no widget da barra: só trazer para frente
		return
	}
	c, ok := m.chatByJID(jid)
	if !ok {
		// Chat que a lista ainda não conhece (primeira mensagem dele):
		// abre assim mesmo; o nome chega com o próximo evento.
		c = ipc.Chat{JID: jid, Name: jid, LastStatus: -1}
	}
	m.pendingOpen = c
	focusOwnWindow()
}

// focusCommands devolve os comandos candidatos para focar a janela de pid no
// compositor/WM atual, em ordem de preferência. Função pura para testes.
func focusCommands(pid int, getenv func(string) string, lookPath func(string) (string, error)) [][]string {
	has := func(bin string) bool { _, err := lookPath(bin); return err == nil }
	pidStr := strconv.Itoa(pid)
	var cmds [][]string
	if getenv("SWAYSOCK") != "" && has("swaymsg") {
		cmds = append(cmds, []string{"swaymsg", "-q", fmt.Sprintf("[pid=%d] focus", pid)})
	}
	if getenv("HYPRLAND_INSTANCE_SIGNATURE") != "" && has("hyprctl") {
		cmds = append(cmds, []string{"hyprctl", "dispatch", "focuswindow", "pid:" + pidStr})
	}
	if getenv("I3SOCK") != "" && has("i3-msg") {
		cmds = append(cmds, []string{"i3-msg", "-q", fmt.Sprintf("[pid=%d] focus", pid)})
	}
	if getenv("WAYLAND_DISPLAY") != "" && strings.Contains(strings.ToUpper(getenv("XDG_CURRENT_DESKTOP")), "KDE") && has("kdotool") {
		cmds = append(cmds, []string{"kdotool", "search", "--pid", pidStr, "windowactivate"})
	}
	if getenv("DISPLAY") != "" && has("xdotool") {
		cmds = append(cmds, []string{"xdotool", "search", "--pid", pidStr, "windowactivate"})
	}
	return cmds
}

func focusNiriWindow(pid int) bool {
	if os.Getenv("NIRI_SOCKET") == "" {
		return false
	}
	if _, err := exec.LookPath("niri"); err != nil {
		return false
	}
	out, err := exec.Command("niri", "msg", "-j", "windows").Output()
	if err != nil {
		return false
	}
	var wins []struct {
		ID  uint64 `json:"id"`
		PID int    `json:"pid"`
	}
	if err := json.Unmarshal(out, &wins); err != nil {
		return false
	}
	for _, w := range wins {
		if w.PID == pid {
			return exec.Command("niri", "msg", "action", "focus-window", "--id", strconv.FormatUint(w.ID, 10)).Run() == nil
		}
	}
	return false
}

// findHostTerminalPID sobe pela árvore de processos até o terminal hospedeiro.
func findHostTerminalPID(startPID int) int {
	pid := startPID
	for i := 0; i < 8 && pid > 1; i++ {
		comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		if terminalComms[strings.TrimSpace(string(comm))] {
			return pid
		}
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return 0
		}
		// stat: "pid (comm) state ppid ..."; o comm pode ter espaços.
		rest := string(stat)
		if idx := strings.LastIndexByte(rest, ')'); idx >= 0 {
			rest = rest[idx+1:]
		}
		var state string
		if _, err := fmt.Sscan(rest, &state, &pid); err != nil {
			return 0
		}
	}
	return 0
}

// focusOwnWindow sobe pela árvore de processos até o terminal que hospeda
// esta TUI e pede ao compositor/WM foco nessa janela. Falhas são silenciosas.
func focusOwnWindow() {
	pid := findHostTerminalPID(os.Getppid())
	if pid == 0 {
		return
	}
	if focusNiriWindow(pid) {
		return
	}
	for _, argv := range focusCommands(pid, os.Getenv, exec.LookPath) {
		if exec.Command(argv[0], argv[1:]...).Run() == nil {
			return
		}
	}
}
