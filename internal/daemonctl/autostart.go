package daemonctl

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// AutostartPath devolve o caminho do arquivo .desktop do XDG Autostart
// ($XDG_CONFIG_HOME/autostart/zapterm-daemon.desktop).
func AutostartPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "autostart", "zapterm-daemon.desktop"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "autostart", "zapterm-daemon.desktop"), nil
}

func autostartEntry(exe string) string {
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=zapterm daemon
Comment=Mantém o zapterm conectado em segundo plano
Exec="%s" daemon
TryExec=%s
Terminal=false
X-GNOME-Autostart-enabled=true
`, exe, exe)
}

func currentExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(exe, " (deleted)"), nil
}

// AutostartOn grava o arquivo XDG Autostart atomicamente para o executável atual.
func AutostartOn() (string, error) {
	p, err := AutostartPath()
	if err != nil {
		return "", err
	}
	exe, err := currentExe()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := paths.WriteAtomic(p, []byte(autostartEntry(exe))); err != nil {
		return "", err
	}
	return p, nil
}

// AutostartOff remove o arquivo XDG Autostart (sem erro se já não existir).
func AutostartOff() (string, error) {
	p, err := AutostartPath()
	if err != nil {
		return "", err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return p, nil
}

// AutostartInfo descreve o estado atual do autostart do daemon.
type AutostartInfo struct {
	Path           string
	XDGEnabled     bool
	SystemdEnabled bool
}

// AutostartStatus consulta se o XDG Autostart (e, se houver, a unit systemd
// de usuário) está ativado.
func AutostartStatus() (AutostartInfo, error) {
	p, err := AutostartPath()
	if err != nil {
		return AutostartInfo{}, err
	}
	info := AutostartInfo{Path: p}
	if _, err := os.Stat(p); err == nil {
		info.XDGEnabled = true
	}
	if _, err := exec.LookPath("systemctl"); err == nil {
		out, err := exec.Command("systemctl", "--user", "is-enabled", "zapterm.service").Output()
		if err == nil && strings.TrimSpace(string(out)) == "enabled" {
			info.SystemdEnabled = true
		}
	}
	return info, nil
}
