package tui

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// O botão é o último da caixa, antes da borda: microfone parado, enviar durante
// a gravação. Procura onde foi desenhado, sem usar a geometria.
func botaoMic(t *testing.T, m *model) (x, y int, icone string) {
	t.Helper()
	y = m.geom().inputY + m.input.Height()
	l := strings.TrimRight(ansi.Strip(strings.Split(m.View().Content, "\n")[y]), " ")
	l = strings.TrimRight(strings.TrimSuffix(l, "│"), " ")
	f := strings.Fields(l)
	icone = f[len(f)-1]
	return ansi.StringWidth(strings.TrimSuffix(l, icone)), y, icone
}

func clicaMic(t *testing.T, m *model, b tea.MouseButton) tea.Cmd {
	t.Helper()
	x, y, _ := botaoMic(t, m)
	return m.onClick(tea.MouseClickMsg{X: x, Y: y, Button: b})
}

func semIcones(t *testing.T, plain bool) {
	antes := icons
	t.Cleanup(func() { icons = antes })
	if plain {
		icons = plainIcons
	}
}

// Desenho e clique batem nos dois conjuntos de ícones, inclusive nos largos.
func TestBotaoGravarNoLugar(t *testing.T) {
	for _, plain := range []bool{false, true} {
		semIcones(t, plain)
		dados(t)
		m := tuiNova(t, novoDaemonFalso(t))
		if _, _, ic := botaoMic(t, m); ic != icons.mic {
			t.Fatalf("plain=%v: parado mostra %q", plain, ic)
		}
		for _, l := range strings.Split(m.View().Content, "\n") {
			if w := ansi.StringWidth(l); w > m.w {
				t.Fatalf("plain=%v: linha com %d colunas: %q", plain, w, ansi.Strip(l))
			}
		}
		m.rec = &recording{recTo: recTo{chat: anaChat, name: "Ana"}}
		m.layout()
		if _, _, ic := botaoMic(t, m); ic != icons.send {
			t.Fatalf("plain=%v: gravando mostra %q", plain, ic)
		}
		clicaMic(t, m, tea.MouseLeft)
		if m.rec != nil {
			t.Fatalf("plain=%v: o clique não encerrou a gravação", plain)
		}
	}
}

// Clicar grava; um clique duplo não envia sem querer; outro clique envia.
func TestBotaoGravaEEnvia(t *testing.T) {
	if _, err := exec.LookPath("gst-launch-1.0"); err != nil {
		t.Skip("sem GStreamer")
	}
	t.Setenv("ZAPTERM_REC_SRC", "audiotestsrc is-live=true")
	dados(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := tuiNova(t, novoDaemonFalso(t))
	clicaMic(t, m, tea.MouseLeft)
	rec := m.rec
	if rec == nil {
		t.Fatalf("não gravou: %s", m.flash)
	}
	t.Cleanup(func() { rec.finish(false, false)() })
	if rec.chat != anaChat {
		t.Fatalf("gravando para %q", rec.chat)
	}
	clicaMic(t, m, tea.MouseLeft)
	if m.rec == nil {
		t.Fatal("o clique duplo encerrou a gravação")
	}
	time.Sleep(micDebounce + 200*time.Millisecond)
	clicaMic(t, m, tea.MouseLeft)
	if m.rec != nil {
		t.Fatal("o segundo clique não enviou")
	}
	clicaMic(t, m, tea.MouseLeft)
	if m.rec != nil {
		t.Fatal("clique duplo no enviar começou outra gravação")
	}
}

// Na revisão, o botão envia o que foi ouvido para a conversa de origem.
func TestBotaoEnviaRevisao(t *testing.T) {
	dados(t)
	m := tuiNova(t, novoDaemonFalso(t))
	m.recReview = &recReview{recTo: recTo{chat: anaChat, name: "Ana"}, path: "/x/a.ogg", seconds: 3}
	m.layout()
	cmd := clicaMic(t, m, tea.MouseLeft)
	if m.recReview != nil || cmd == nil {
		t.Fatal("não enviou")
	}
	if d, ok := cmd().(recDoneMsg); !ok || !d.send || d.chat != anaChat || d.path != "/x/a.ogg" {
		t.Fatalf("%+v", d)
	}
}

// Casos em que o clique não pode ligar o microfone.
func TestBotaoNaoGrava(t *testing.T) {
	casos := map[string]func(*model){
		"só admins": func(m *model) { m.groupStates = map[string]ipc.GroupState{m.active: {Announce: true}} },
		"anexo":     func(m *model) { m.attach = &attachment{path: "/x/a.pdf", name: "a.pdf"} },
		"reagindo":  func(m *model) { m.reacting = true },
	}
	for nome, prep := range casos {
		t.Run(nome, func(t *testing.T) {
			dados(t)
			cache := t.TempDir()
			t.Setenv("XDG_CACHE_HOME", cache)
			t.Setenv("PATH", "")
			m := tuiNova(t, novoDaemonFalso(t))
			x, y, _ := botaoMic(t, m)
			prep(m)
			m.layout()
			m.onClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			if fs, _ := filepath.Glob(filepath.Join(cache, "*", "rec")); m.rec != nil || len(fs) != 0 {
				t.Fatal("tentou gravar")
			}
			if m.flash == "" {
				t.Fatal("não disse por quê")
			}
			if nome == "anexo" && m.attach == nil {
				t.Fatal("perdeu o anexo")
			}
		})
	}
	// Botão direito e o rodapé não gravam.
	dados(t)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("PATH", "")
	m := tuiNova(t, novoDaemonFalso(t))
	clicaMic(t, m, tea.MouseRight)
	x, _, _ := botaoMic(t, m)
	m.onClick(tea.MouseClickMsg{X: x, Y: m.geom().footerY, Button: tea.MouseLeft})
	if fs, _ := filepath.Glob(filepath.Join(cache, "*", "rec")); m.rec != nil || len(fs) != 0 {
		t.Fatal("tentou gravar")
	}
}
