package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// Abrir uma conversa pela notificação ou por um resultado da busca não apaga
// nem leva para outra conversa o que está no campo.
func TestAbrirNaoPerdeNemDesviaOQueSeEscreve(t *testing.T) {
	resposta := ipc.Message{ID: "q", Chat: anaChat, SenderName: "Ana", TS: 5, Kind: "text", Text: "oi"}
	anexo := &attachment{path: "/x/a.pdf", name: "a.pdf"}
	abrir := map[string]func(*model, string){
		"notificação": func(m *model, jid string) { rodar(m, evento(m, ipc.EvOpen, ipc.Open{Chat: jid})) },
		"busca": func(m *model, jid string) {
			c, _ := m.chatByJID(jid)
			m.hits = []ipc.SearchHit{{Chat: c, Message: ipc.Message{ID: "h", Chat: jid, TS: 9}}}
			rodar(m, m.open(m.hitEntries()[0]))
		},
	}
	for nome, f := range abrir {
		for _, destino := range []string{gChat, anaChat} {
			t.Run(nome+" "+destino, func(t *testing.T) {
				dados(t)
				m := tuiNova(t, novoDaemonFalso(t))
				digitar(m, "para a ana")
				m.replyTo, m.attach = &resposta, anexo
				m.mentioned = map[string]string{"@Bia": "b@lid"}
				f(m, destino)
				if m.active != destino {
					t.Fatalf("abriu %q", m.active)
				}
				if destino == gChat {
					if m.input.Value() != "" || m.replyTo != nil || m.attach != nil || len(m.mentioned) != 0 {
						t.Fatalf("foi para o grupo: %q %v %v %v", m.input.Value(), m.replyTo, m.attach, m.mentioned)
					}
					vai(m, anaChat)
				}
				if m.input.Value() != "para a ana" || m.replyTo == nil || m.attach == nil || m.mentioned["@Bia"] == "" {
					t.Fatalf("perdeu: %q %v %v %v", m.input.Value(), m.replyTo, m.attach, m.mentioned)
				}
			})
		}
		// Reabrir a mesma conversa não cancela uma edição.
		t.Run(nome+" editando", func(t *testing.T) {
			dados(t)
			m := tuiNova(t, novoDaemonFalso(t))
			m.editing = &ipc.Message{ID: "m", Chat: anaChat, FromMe: true, Kind: "text", Text: "antigo"}
			m.input.SetValue("editado")
			f(m, anaChat)
			if m.editing == nil || m.input.Value() != "editado" {
				t.Fatalf("%v %q", m.editing, m.input.Value())
			}
			// Para outra conversa, a edição é cancelada e não vira texto lá.
			f(m, gChat)
			if m.editing != nil || m.input.Value() != "" {
				t.Fatalf("%v %q", m.editing, m.input.Value())
			}
		})
	}
}

// O Esc que descarta um anexo apaga o que o zapterm criou (print colado, prévia),
// mas não o arquivo que o usuário escolheu.
func TestEscDescartaOAnexoTemporario(t *testing.T) {
	dados(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // o teste cria arquivos no cache
	m := tuiNova(t, novoDaemonFalso(t))
	cache, err := paths.CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "paste")
	_ = os.MkdirAll(dir, 0o700)
	colado, prev, outro := filepath.Join(dir, "a.png"), filepath.Join(dir, "a.preview.png"), filepath.Join(dir, "b.png")
	meu := filepath.Join(t.TempDir(), "meu.pdf")
	for _, p := range []string{colado, prev, outro, meu} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.attach = &attachment{path: colado, preview: prev, image: true, more: []attachment{{path: outro}, {path: meu}}}
	tecla(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.attach != nil {
		t.Fatal("o anexo não saiu")
	}
	for _, p := range []string{colado, prev, outro} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s devia ter sido apagado", filepath.Base(p))
		}
	}
	if _, err := os.Stat(meu); err != nil {
		t.Errorf("o arquivo do usuário foi apagado: %v", err)
	}
}
