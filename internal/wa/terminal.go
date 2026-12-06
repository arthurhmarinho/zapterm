package wa

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/arthurhmarinho/zapterm/internal/config"
)

// knownTerminals: o que tentar, na ordem, quando nada foi configurado. Cada
// um já leva a classe "zapterm" (para o compositor achar a janela) e o que o
// terminal exige antes do comando.
var knownTerminals = [][]string{
	{"kitty", "--class", "zapterm"},
	{"foot", "-a", "zapterm"},
	{"alacritty", "--class", "zapterm", "-e"},
	{"wezterm", "start", "--class", "zapterm", "--"},
	{"ghostty", "--class=zapterm", "-e"},
	{"xdg-terminal-exec"},
	// Debian, Ubuntu e Mint: o terminal da área de trabalho (gnome-terminal no
	// Cinnamon) e, por último, o que o sistema marcou como padrão.
	{"gnome-terminal", "--class=zapterm", "--"},
	{"x-terminal-emulator", "-e"},
	{"xterm", "-class", "zapterm", "-e"},
}

// Origem do terminal escolhido, para o doctor dizer de onde veio.
const (
	TermConfig = "[interface] terminal"
	TermEnv    = "$TERMINAL"
	TermAuto   = "detectado"
)

// pickTerminal devolve o comando do terminal (sem o zapterm no fim) e de
// onde veio: 1. [interface] terminal do config; 2. $TERMINAL -e; 3. o
// primeiro instalado de knownTerminals. lookPath é parâmetro para o teste não
// depender do que está instalado.
func pickTerminal(cfg []string, termEnv string, lookPath func(string) (string, error)) (argv []string, source string, err error) {
	found := func(name string) bool { _, e := lookPath(name); return e == nil }
	if len(cfg) > 0 && found(cfg[0]) {
		return append([]string(nil), cfg...), TermConfig, nil
	}
	if f := strings.Fields(termEnv); len(f) > 0 && found(f[0]) {
		return append(f, "-e"), TermEnv, nil
	}
	for _, t := range knownTerminals {
		if found(t[0]) {
			return append([]string(nil), t...), TermAuto, nil
		}
	}
	return nil, "", errors.New("nenhum terminal encontrado (defina [interface] terminal no config ou $TERMINAL)")
}

// TerminalCommand é o terminal que o clique (notificação, widget) abre, com o
// que está instalado agora.
func TerminalCommand(cfg config.Config) (argv []string, source string, err error) {
	return pickTerminal(cfg.Interface.Terminal, os.Getenv("TERMINAL"), exec.LookPath)
}

// selfExe é o caminho do zapterm para pôr no fim do comando do terminal. Se o
// binário foi trocado com o daemon vivo, o caminho do processo ganha
// " (deleted)" e não existe mais: cai para o que o PATH achar.
func selfExe(lookPath func(string) (string, error)) (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe = strings.TrimSuffix(exe, " (deleted)")
		if _, serr := os.Stat(exe); serr == nil {
			return exe, nil
		}
	}
	return lookPath("zapterm")
}

// TerminalArgv é o comando completo: o terminal escolhido e o zapterm no fim.
func TerminalArgv(cfg config.Config) ([]string, error) {
	argv, _, err := TerminalCommand(cfg)
	if err != nil {
		return nil, err
	}
	exe, err := selfExe(exec.LookPath)
	if err != nil {
		return nil, err
	}
	return append(argv, exe), nil
}

// Launch troca este processo por um terminal rodando o zapterm: é o que o
// atalho do menu chama (`zapterm launch`). Só volta se falhar.
func Launch(cfg config.Config) error {
	argv, err := TerminalArgv(cfg)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// openTerminal abre o zapterm numa janela nova de terminal, desligada do
// daemon (setsid). env entra no ambiente do processo (ex.: ZAPTERM_OPEN=jid).
func (d *Daemon) openTerminal(env ...string) error {
	argv, err := TerminalArgv(d.cfg)
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := startTerminal(cmd); err != nil {
		return err
	}
	// Sem o Wait o processo que sair vira zumbi até o daemon acabar.
	d.goSafe("janela do terminal", func() { _ = cmd.Wait() })
	return nil
}

// startTerminal abre a janela; os testes trocam, para nenhum abrir uma de
// verdade (com a conta de quem roda).
var startTerminal = (*exec.Cmd).Start
