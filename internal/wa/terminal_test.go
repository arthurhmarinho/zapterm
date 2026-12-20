package wa

import (
	"errors"
	"reflect"
	"testing"
)

// instalados devolve um LookPath que só "acha" os programas da lista.
func instalados(nomes ...string) func(string) (string, error) {
	return func(n string) (string, error) {
		for _, x := range nomes {
			if x == n {
				return "/usr/bin/" + n, nil
			}
		}
		return "", errors.New("não achei")
	}
}

func TestPickTerminal(t *testing.T) {
	casos := []struct {
		nome     string
		cfg      []string
		env      string
		instal   []string
		wantArgv []string
		wantSrc  string
		wantErr  bool
	}{
		{"config vence tudo", []string{"foot", "-a", "x"}, "kitty", []string{"foot", "kitty"}, []string{"foot", "-a", "x"}, TermConfig, false},
		{"config com programa que falta cai no TERMINAL", []string{"sumiu"}, "foot", []string{"foot"}, []string{"foot", "-a", "zapterm"}, TermEnv, false},
		{"TERMINAL leva -e", nil, "alacritty", []string{"alacritty", "kitty"}, []string{"alacritty", "--class", "zapterm", "-e"}, TermEnv, false},
		{"TERMINAL com argumentos", nil, "wezterm start", []string{"wezterm"}, []string{"wezterm", "start", "--class", "zapterm", "-e"}, TermEnv, false},
		{"TERMINAL que falta é ignorado", nil, "sumiu", []string{"foot"}, []string{"foot", "-a", "zapterm"}, TermAuto, false},
		{"kitty primeiro", nil, "", []string{"foot", "kitty", "alacritty"}, []string{"kitty", "--class", "zapterm"}, TermAuto, false},
		{"ghostty vence foot e alacritty", nil, "", []string{"foot", "alacritty", "ghostty"}, []string{"ghostty", "--class=zapterm", "-e"}, TermAuto, false},
		{"wezterm vence foot e alacritty", nil, "", []string{"foot", "alacritty", "wezterm"}, []string{"wezterm", "start", "--class", "zapterm", "--"}, TermAuto, false},
		{"konsole vence foot e xterm", nil, "", []string{"foot", "xterm", "konsole"}, []string{"konsole", "--separate", "--qwindowtitle", "zapterm", "-e"}, TermAuto, false},
		{"wezterm vence ghostty? não, ghostty vem antes", nil, "", []string{"wezterm", "ghostty"}, []string{"ghostty", "--class=zapterm", "-e"}, TermAuto, false},
		{"foot vence alacritty", nil, "", []string{"foot", "alacritty"}, []string{"foot", "-a", "zapterm"}, TermAuto, false},
		{"xdg-terminal-exec por último", nil, "", []string{"xdg-terminal-exec"}, []string{"xdg-terminal-exec"}, TermAuto, false},
		{"gnome-terminal no Mint", nil, "", []string{"gnome-terminal", "x-terminal-emulator", "xterm"}, []string{"gnome-terminal", "--class=zapterm", "--"}, TermAuto, false},
		{"x-terminal-emulator antes do xterm", nil, "", []string{"x-terminal-emulator", "xterm"}, []string{"x-terminal-emulator", "-e"}, TermAuto, false},
		{"xterm por último", nil, "", []string{"xterm"}, []string{"xterm", "-class", "zapterm", "-e"}, TermAuto, false},
		{"kitty vence o gnome-terminal", nil, "", []string{"gnome-terminal", "kitty"}, []string{"kitty", "--class", "zapterm"}, TermAuto, false},
		{"nenhum", nil, "", nil, nil, "", true},
		{"config kitty ganha a classe", []string{"kitty"}, "", []string{"kitty"}, []string{"kitty", "--class", "zapterm"}, TermConfig, false},
		{"config com caminho", []string{"/usr/bin/kitty", "-1"}, "", []string{"/usr/bin/kitty"}, []string{"/usr/bin/kitty", "--class", "zapterm", "-1"}, TermConfig, false},
		{"config kitty com classe própria", []string{"kitty", "--class=meu"}, "", []string{"kitty"}, []string{"kitty", "--class=meu"}, TermConfig, false},
		{"config foot com app-id próprio", []string{"foot", "--app-id=x"}, "", []string{"foot"}, []string{"foot", "--app-id=x"}, TermConfig, false},
		{"config wezterm start", []string{"wezterm", "start", "--"}, "", []string{"wezterm"}, []string{"wezterm", "start", "--class", "zapterm", "--"}, TermConfig, false},
		{"config wezterm sem start", []string{"wezterm", "-e"}, "", []string{"wezterm"}, []string{"wezterm", "-e"}, TermConfig, false},
		{"config terminal desconhecido", []string{"st", "-e"}, "", []string{"st"}, []string{"st", "-e"}, TermConfig, false},
		{"TERMINAL com caminho", nil, "/usr/bin/foot", []string{"/usr/bin/foot"}, []string{"/usr/bin/foot", "-a", "zapterm"}, TermEnv, false},
		{"TERMINAL ptyxis usa tabela", nil, "ptyxis", []string{"ptyxis"}, []string{"ptyxis", "--new-window", "--"}, TermEnv, false},
		{"TERMINAL xfce4-terminal usa tabela", nil, "xfce4-terminal", []string{"xfce4-terminal"}, []string{"xfce4-terminal", "--disable-server", "-x"}, TermEnv, false},
		{"TERMINAL xdg-terminal-exec", nil, "xdg-terminal-exec", []string{"xdg-terminal-exec"}, []string{"xdg-terminal-exec", "-e"}, TermEnv, false},
	}
	for _, c := range casos {
		argv, src, err := pickTerminal(c.cfg, c.env, instalados(c.instal...))
		if (err != nil) != c.wantErr || !reflect.DeepEqual(argv, c.wantArgv) || src != c.wantSrc {
			t.Errorf("%s: got %v %q %v", c.nome, argv, src, err)
		}
	}
}

// O resultado não pode apontar para a tabela global: quem o altera (append do
// zapterm no fim) estragaria a próxima escolha.
func TestPickTerminalNaoCompartilhaTabela(t *testing.T) {
	a, _, _ := pickTerminal(nil, "", instalados("kitty"))
	a = append(a[:1], "lixo")
	b, _, _ := pickTerminal(nil, "", instalados("kitty"))
	if !reflect.DeepEqual(b, []string{"kitty", "--class", "zapterm"}) {
		t.Fatalf("tabela global alterada: %v", b)
	}
}

// A tabela já traz a classe: withAppClass não pode pôr de novo.
func TestWithAppClassNaoDuplica(t *testing.T) {
	for _, term := range knownTerminals {
		if got := withAppClass(term); !reflect.DeepEqual(got, term) {
			t.Errorf("%v virou %v", term, got)
		}
	}
}

func TestPickTerminalNaoCompartilhaConfig(t *testing.T) {
	for _, cfg := range [][]string{{"kitty", "--class=meu"}, {"st", "-e"}, {"kitty", "-1"}} {
		original := append([]string(nil), cfg...)
		argv, _, _ := pickTerminal(cfg, "", instalados(cfg[0]))
		argv[0], argv[len(argv)-1] = "lixo", "lixo"
		if !reflect.DeepEqual(cfg, original) {
			t.Errorf("config alterado: %v, era %v", cfg, original)
		}
	}
}

func TestSelfExe(t *testing.T) {
	// O binário de teste existe, então é ele mesmo.
	if exe, err := selfExe(instalados()); err != nil || exe == "" {
		t.Fatalf("selfExe com o binário presente: %q %v", exe, err)
	}
}

func TestPickTerminalDesktop(t *testing.T) {
	casos := []struct {
		nome     string
		de       string
		instal   []string
		wantArgv []string
	}{
		{"KDE escolhe konsole", "KDE", []string{"xterm", "foot", "konsole"}, []string{"konsole", "--separate", "--qwindowtitle", "zapterm", "-e"}},
		{"GNOME escolhe ptyxis", "GNOME", []string{"xterm", "foot", "ptyxis", "gnome-terminal"}, []string{"ptyxis", "--new-window", "--"}},
		{"GNOME sem ptyxis escolhe gnome-terminal", "ubuntu:GNOME", []string{"xterm", "foot", "gnome-terminal"}, []string{"gnome-terminal", "--class=zapterm", "--"}},
		{"XFCE escolhe xfce4-terminal", "XFCE", []string{"xterm", "foot", "xfce4-terminal"}, []string{"xfce4-terminal", "--disable-server", "-x"}},
		{"MATE escolhe mate-terminal", "MATE", []string{"xterm", "foot", "mate-terminal"}, []string{"mate-terminal", "--class=zapterm", "--"}},
		{"Cinnamon escolhe gnome-terminal", "X-Cinnamon", []string{"xterm", "foot", "gnome-terminal"}, []string{"gnome-terminal", "--class=zapterm", "--"}},
		{"terminal gráfico vence DE nativo", "XFCE", []string{"xfce4-terminal", "kitty"}, []string{"kitty", "--class", "zapterm"}},
		{"sem gráfico nem DE cai no fallback", "SWAY", []string{"alacritty", "xterm"}, []string{"alacritty", "--class", "zapterm", "-e"}},
	}
	for _, c := range casos {
		argv, src, err := pickTerminalDesktop(nil, "", c.de, instalados(c.instal...))
		if err != nil || src != TermAuto || !reflect.DeepEqual(argv, c.wantArgv) {
			t.Errorf("%s: got %v %q %v, want %v", c.nome, argv, src, err, c.wantArgv)
		}
	}
}

func TestCallTerminalArgvNovosTerminais(t *testing.T) {
	exe := "/usr/bin/zapterm"
	casos := []struct {
		argv []string
		want []string
	}{
		{[]string{"konsole", "--separate", "--qwindowtitle", "zapterm", "-e"}, []string{"konsole", "--separate", "--qwindowtitle", "zapterm-call", "-e", exe, "call"}},
		{[]string{"ptyxis", "--new-window", "--"}, []string{"ptyxis", "--new-window", "--", exe, "call"}},
		{[]string{"xfce4-terminal", "--disable-server", "-x"}, []string{"xfce4-terminal", "--disable-server", "-x", exe, "call"}},
		{[]string{"tilix", "--class=zapterm", "-e"}, []string{"tilix", "--class=zapterm-call", "-e", exe, "call"}},
		{[]string{"mate-terminal", "--class=zapterm", "--"}, []string{"mate-terminal", "--class=zapterm-call", "--", exe, "call"}},
		{[]string{"terminator", "--classname=zapterm", "-x"}, []string{"terminator", "--classname=zapterm-call", "-x", exe, "call"}},
		{[]string{"/opt/zapterm/konsole", "--separate", "--qwindowtitle", "zapterm", "-e"}, []string{"/opt/zapterm/konsole", "--separate", "--qwindowtitle", "zapterm-call", "-e", exe, "call"}},
	}
	for _, c := range casos {
		if got := callTerminalArgv(c.argv, exe); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.argv, got, c.want)
		}
	}
}
