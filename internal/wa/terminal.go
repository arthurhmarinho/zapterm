package wa

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/arthurhmarinho/zapterm/internal/config"
)

// knownTerminals: o que tentar, na ordem, quando nada foi configurado. Cada
// um já leva o que o terminal exige antes do comando e, se ele aceitar, a
// classe "zapterm" (para o compositor achar a janela).
//
// A janela só tem a classe se o terminal a recebe ao ser aberto. O `zapterm`
// rodado num terminal já aberto fica com a classe desse terminal, porque no
// Wayland só o próprio terminal define o app_id.
var knownTerminals = [][]string{
	{"kitty", "--class", "zapterm"},
	{"ghostty", "--class=zapterm", "-e"},
	{"wezterm", "start", "--class", "zapterm", "--"},
	{"konsole", "--separate", "--qwindowtitle", "zapterm", "-e"},
	{"ptyxis", "--new-window", "--"},
	{"gnome-terminal", "--class=zapterm", "--"},
	{"xfce4-terminal", "--disable-server", "-x"},
	{"tilix", "--class=zapterm", "-e"},
	{"mate-terminal", "--class=zapterm", "--"},
	{"terminator", "--classname=zapterm", "-x"},
	{"foot", "-a", "zapterm"},
	{"alacritty", "--class", "zapterm", "-e"},
	{"xdg-terminal-exec"},
	{"x-terminal-emulator", "-e"},
	{"xterm", "-class", "zapterm", "-e"},
}

// graphicTerminals: terminais com suporte ao protocolo gráfico do kitty,
// priorizados na detecção automática para exibir fotos e figurinhas inline.
var graphicTerminals = []string{"kitty", "ghostty", "wezterm", "konsole"}

// desktopTerminals mapeia ambientes gráficos (XDG_CURRENT_DESKTOP) aos seus
// terminais nativos.
var desktopTerminals = []struct {
	desktop string
	terms   []string
}{
	{"KDE", []string{"konsole"}},
	{"GNOME", []string{"ptyxis", "gnome-terminal"}},
	{"XFCE", []string{"xfce4-terminal"}},
	{"MATE", []string{"mate-terminal"}},
	{"CINNAMON", []string{"gnome-terminal"}},
}

// appClass diz como passar a classe (ou título, no caso do konsole) "zapterm"
// a cada terminal conhecido: o que acrescentar e as opções que mostram que o
// comando já define uma.
var appClass = map[string]struct{ add, set []string }{
	"kitty":          {[]string{"--class", "zapterm"}, []string{"--class"}},
	"foot":           {[]string{"-a", "zapterm"}, []string{"-a", "--app-id"}},
	"alacritty":      {[]string{"--class", "zapterm"}, []string{"--class"}},
	"ghostty":        {[]string{"--class=zapterm"}, []string{"--class"}},
	"wezterm":        {[]string{"--class", "zapterm"}, []string{"--class"}}, // só depois do start
	"konsole":        {[]string{"--qwindowtitle", "zapterm"}, []string{"--qwindowtitle"}},
	"gnome-terminal": {[]string{"--class=zapterm"}, []string{"--class"}},
	"tilix":          {[]string{"--class=zapterm"}, []string{"--class"}},
	"mate-terminal":  {[]string{"--class=zapterm"}, []string{"--class"}},
	"terminator":     {[]string{"--classname=zapterm"}, []string{"--classname"}},
	"xterm":          {[]string{"-class", "zapterm"}, []string{"-class"}},
}

// withAppClass devolve uma cópia de argv com a classe "zapterm", se o
// terminal for conhecido e o comando ainda não definir uma.
func withAppClass(argv []string) []string {
	out := append([]string(nil), argv...)
	if len(out) == 0 {
		return out
	}
	name := filepath.Base(out[0])
	class, ok := appClass[name]
	if !ok {
		return out
	}
	for _, arg := range out[1:] {
		for _, opt := range class.set {
			if arg == opt || strings.HasPrefix(arg, opt+"=") {
				return out
			}
		}
	}
	at := 1
	if name == "wezterm" {
		if len(out) < 2 || out[1] != "start" {
			return out
		}
		at = 2
	}
	return slices.Insert(out, at, class.add...)
}

// Origem do terminal escolhido, para o doctor dizer de onde veio.
const (
	TermConfig = "[interface] terminal"
	TermEnv    = "$TERMINAL"
	TermAuto   = "detectado"
)

// pickTerminal devolve o comando do terminal (sem o zapterm no fim) e de
// onde veio: 1. [interface] terminal do config; 2. $TERMINAL; 3. terminais
// com protocolo gráfico do kitty; 4. terminal nativo do DE (XDG_CURRENT_DESKTOP);
// 5. restante de knownTerminals. Nos dois primeiros a classe entra por
// withAppClass. lookPath é parâmetro para o teste não depender do que está
// instalado.
func pickTerminal(cfg []string, termEnv string, lookPath func(string) (string, error)) (argv []string, source string, err error) {
	return pickTerminalDesktop(cfg, termEnv, "", lookPath)
}

func knownTerminalByName(name string) ([]string, bool) {
	for _, t := range knownTerminals {
		if t[0] == name {
			return append([]string(nil), t...), true
		}
	}
	return nil, false
}

func pickTerminalDesktop(cfg []string, termEnv, desktopEnv string, lookPath func(string) (string, error)) (argv []string, source string, err error) {
	found := func(name string) bool { _, e := lookPath(name); return e == nil }
	if len(cfg) > 0 && found(cfg[0]) {
		return withAppClass(cfg), TermConfig, nil
	}
	if f := strings.Fields(termEnv); len(f) > 0 && found(f[0]) {
		// Só o nome de um terminal conhecido: usa a forma da tabela, que já
		// sabe o que ele exige antes do comando.
		if len(f) == 1 {
			name := filepath.Base(f[0])
			if name != "xdg-terminal-exec" {
				if t, ok := knownTerminalByName(name); ok {
					t[0] = f[0]
					return t, TermEnv, nil
				}
			}
		}
		return append(withAppClass(f), "-e"), TermEnv, nil
	}
	// Prioriza terminais com suporte a gráficos do kitty.
	for _, name := range graphicTerminals {
		if found(name) {
			if t, ok := knownTerminalByName(name); ok {
				return t, TermAuto, nil
			}
		}
	}
	// Depois, o terminal nativo do ambiente gráfico atual.
	upperDE := strings.ToUpper(desktopEnv)
	if upperDE != "" {
		for _, entry := range desktopTerminals {
			if strings.Contains(upperDE, entry.desktop) {
				for _, name := range entry.terms {
					if found(name) {
						if t, ok := knownTerminalByName(name); ok {
							return t, TermAuto, nil
						}
					}
				}
			}
		}
	}
	// Por último, o restante de knownTerminals.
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
	return pickTerminalDesktop(cfg.Interface.Terminal, os.Getenv("TERMINAL"), os.Getenv("XDG_CURRENT_DESKTOP"), exec.LookPath)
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

// CallTerminalArgv monta o comando para abrir a janela compacta de chamada (`zapterm call`).
func CallTerminalArgv(cfg config.Config) ([]string, error) {
	argv, _, err := TerminalCommand(cfg)
	if err != nil {
		return nil, err
	}
	exe, err := selfExe(exec.LookPath)
	if err != nil {
		return nil, err
	}
	return callTerminalArgv(argv, exe), nil
}

func callTerminalArgv(argv []string, exe string) []string {
	if len(argv) > 0 && filepath.Base(argv[0]) == "kitty" {
		return []string{
			argv[0],
			"--class", "zapterm-call",
			"-o", "remember_window_size=no",
			"-o", "initial_window_width=56c",
			"-o", "initial_window_height=24c",
			"--", exe, "call",
		}
	}
	out := make([]string, len(argv))
	for i, a := range argv {
		if i > 0 {
			a = strings.ReplaceAll(a, "zapterm", "zapterm-call")
		}
		out[i] = a
	}
	return append(out, exe, "call")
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
