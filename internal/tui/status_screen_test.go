package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/demo"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// modeloDemo: TUI na demonstração, com a conversa da Marina aberta, rolada,
// com rascunho e uma mensagem selecionada.
func modeloDemo(t *testing.T, w, h int, imagens bool) (*model, *ipc.Server) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	m := newModel(cli)
	m.imgs.enabled = imagens
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.Update(m.loadChats()())
	m.Update(m.loadStatus()())
	m.Update(m.loadStatuses()())
	c := m.list[0]
	m.open(c)
	m.Update(m.loadMessages(c.JID, 0)())
	m.input.SetValue("rascunho secreto")
	m.layout()
	m.setSel(2)
	m.flash = ""
	return m, srv
}

func tela(m *model) string { return ansi.Strip(m.View().Content) }

// vazamentos: o que só existe na conversa, na lista de chats e nos rodapés.
var vazamentos = []string{"rascunho secreto", "fechado, te vejo lá", "Umas 15h", "Mensagem apagada", "Pesquisar conversa",
	"N.lidas", "Não lidas", "Arquivadas", "Trilha de sábado", "Família", "❯", "conversa\n", "ctrl+r responder", "enter abrir"}

func TestSecaoStatusNaoVazaAConversa(t *testing.T) {
	antes := icons
	t.Cleanup(func() { icons = antes })
	for _, dim := range [][2]int{{70, 16}, {80, 24}, {140, 40}} {
		for _, imagens := range []bool{true, false} {
			for _, nerd := range []bool{true, false} {
				icons = antes
				if !nerd {
					icons = plainIcons
				}
				t.Run(fmt.Sprintf("%dx%d imagens=%v nerd=%v", dim[0], dim[1], imagens, nerd), func(t *testing.T) {
					m, _ := modeloDemo(t, dim[0], dim[1], imagens)
					runCmd(m, m.toggleStatus())
					conferir := func(estado string, querem ...string) {
						t.Helper()
						full := m.View().Content
						s := ansi.Strip(full)
						for _, v := range vazamentos {
							if strings.Contains(s, v) {
								t.Errorf("%s: vazou %q\n%s", estado, v, s)
							}
						}
						for _, q := range querem {
							if !strings.Contains(s, q) {
								t.Errorf("%s: faltou %q\n%s", estado, q, s)
							}
						}
						lines := strings.Split(full, "\n")
						if len(lines) != dim[1] {
							t.Errorf("%s: %d linhas, quer %d", estado, len(lines), dim[1])
						}
						for i, l := range lines {
							if w := ansi.StringWidth(l); w > dim[0] {
								t.Errorf("%s: linha %d com %d colunas", estado, i, w)
							}
						}
						if m.View().Cursor != nil {
							t.Errorf("%s: cursor da conversa na tela", estado)
						}
					}
					conferir("lista", "Conversas · Status ●2", "Meu status", "Marina Alves", "Recentes", "escolha alguém")
					// Cada pessoa, cada status.
					for i := range m.stories.groups {
						m.stories.sel = i
						m.showStatusSel()
						for j := range m.stories.groups[i].items {
							runCmd(m, m.showStatus(j))
							it, _ := m.stories.item()
							want := []string{m.stories.groups[i].name}
							switch {
							case it.Kind == "text":
								want = append(want, strings.Fields(it.Text)[0])
							case it.Kind == "video":
								want = append(want, "0:14", "ctrl+o", "show de ontem")
							default:
								want = append(want, "a entrada")
							}
							conferir(it.ID, want...)
						}
					}
					runCmd(m, m.newStatusForm())
					m.form.fields[0].in.SetValue("digitando aqui")
					conferir("formulário", "Novo status", "digitando aqui")
					m.closeForm()
					m.popup = &popMenu{title: "Publicar este texto no seu status? Vai para todos os seus contatos (312 pessoas).",
						opts: []popOpt{{"Publicar", nil}, {"Cancelar", nil}}, sel: 1}
					conferir("confirmação", "Publicar", "Cancelar", "312")
				})
			}
		}
	}
}

// Ida e volta: a tela é a mesma, célula por célula, e o estado também.
func TestStatusVoltaExatamenteAoQueEra(t *testing.T) {
	tecla := func(m *model, code rune, mod tea.KeyMod) {
		_, cmd := m.Update(tea.KeyPressMsg{Code: code, Mod: mod})
		runCmd(m, cmd)
	}
	for nome, sair := range map[string]func(*model){
		"esc":   func(m *model) { tecla(m, tea.KeyEscape, 0) },
		"alt+r": func(m *model) { tecla(m, 'r', tea.ModAlt) },
		"clique": func(m *model) {
			_, cmd := m.Update(tea.MouseClickMsg{X: sectionsX + 1, Y: 1, Button: tea.MouseLeft})
			runCmd(m, cmd)
		},
	} {
		for _, aberto := range []bool{false, true} {
			m, _ := modeloDemo(t, 120, 20, false)
			m.vp.SetYOffset(3)
			m.replyTo = &m.msgs[1]
			m.layout()
			m.refreshMessages(false)
			// Deixa a Marina vista antes: ver status muda o ●N, e não é isso que
			// se confere aqui.
			antes, off, sel := m.View().Content, m.vp.YOffset(), m.msgSel
			tecla(m, 'r', tea.ModAlt)
			if m.stories == nil || m.View().Content == antes {
				t.Fatalf("%s: não abriu", nome)
			}
			if aberto {
				m.stories.sel = 0 // o seu: não mexe em nada
				tecla(m, tea.KeyEnter, 0)
				tecla(m, tea.KeyEscape, 0) // fecha o status, continua na seção
				if m.stories == nil {
					t.Fatal("o primeiro esc saiu da seção")
				}
			}
			// Texto digitado ou colado não pode ir para o rascunho.
			tecla(m, 'x', 0)
			m.Update(tea.PasteMsg{Content: "colado"})
			sair(m)
			if m.stories != nil {
				t.Fatalf("%s: não saiu", nome)
			}
			m.flash = ""
			if m.vp.YOffset() != off || m.msgSel != sel || m.input.Value() != "rascunho secreto" || m.replyTo == nil {
				t.Fatalf("%s: estado mudou", nome)
			}
			if got := m.View().Content; got != antes {
				t.Errorf("%s (aberto=%v): a tela mudou\n%s\n----\n%s", nome, aberto, ansi.Strip(antes), ansi.Strip(got))
			}
		}
	}
}

func TestStatusDevolveABusca(t *testing.T) {
	m, _ := modeloDemo(t, 120, 30, false)
	m.startSearch()
	m.search.SetValue("mar")
	m.applyFilter()
	antes := m.View().Content
	_, _, st := m.sectionTabs()
	m.Update(tea.MouseClickMsg{X: st[0], Y: 1, Button: tea.MouseLeft})
	if m.stories == nil || m.searching {
		t.Fatal("o clique em Status não abriu a seção")
	}
	if strings.Contains(tela(m), "mar ") {
		t.Fatal("a busca aparece na seção")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.searching || m.search.Value() != "mar" || m.View().Content != antes {
		t.Fatal("a busca não voltou como estava")
	}
}

// O título com as seções não muda a geometria nem a tela Eu.
func TestTituloComAsSecoes(t *testing.T) {
	m, _ := modeloDemo(t, 120, 30, false)
	g := m.geom()
	if g.titleY != 0 || g.searchY != 2 || g.chipsY != 5 || g.itemsY != 9 {
		t.Fatalf("geometria: %+v", g)
	}
	lines := strings.Split(tela(m), "\n")
	if !strings.Contains(lines[0], "Você (demonstração)") || !strings.HasPrefix(lines[1][sectionsX:], "Conversas · Status ●2") {
		t.Fatalf("título:\n%s\n%s", lines[0], lines[1])
	}
	runCmd(m, m.clickList(g, 10, 0, tea.MouseClickMsg{X: 10, Y: 0}))
	if !m.meOpen {
		t.Fatal("clique no nome não abre a tela Eu")
	}
	// A seção por cima da tela Eu; sair devolve a tela Eu.
	runCmd(m, m.toggleStatus())
	if !strings.Contains(tela(m), "Recentes") {
		t.Fatal("a seção não cobriu a tela Eu")
	}
	runCmd(m, m.toggleStatus())
	if !m.meOpen || !strings.Contains(tela(m), "Desconectar") {
		t.Fatal("a tela Eu não voltou")
	}
}

func TestStatusTeclasECliques(t *testing.T) {
	m, _ := modeloDemo(t, 120, 36, false)
	runCmd(m, m.toggleStatus())
	s := m.stories
	nome := func() string { return s.groups[s.sel].name }
	// ↑/↓ escolhem a pessoa; abrindo, já mostram o status dela.
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if nome() != "Bia Costa" || s.open {
		t.Fatalf("↓: %s %v", nome(), s.open)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCmd(m, cmd)
	if !s.open {
		t.Fatal("enter não abriu")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if it, _ := s.item(); it.SenderName != "Marina Alves" {
		t.Fatalf("↑ com status aberto: %+v", it)
	}
	// Terços do painel.
	g := m.geom()
	clique := func(x, y int) {
		_, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		runCmd(m, cmd)
	}
	clique(g.chatX+g.chatW-2, 10)
	if s.idx != 1 {
		t.Fatalf("terço direito: %d", s.idx)
	}
	clique(g.chatX+g.chatW/2, 10)
	if s.idx != 1 {
		t.Fatal("o meio não anda")
	}
	clique(g.chatX+1, 10)
	if s.idx != 0 {
		t.Fatalf("terço esquerdo: %d", s.idx)
	}
	// Clique na lista abre a pessoa certa, com e sem rolagem.
	for y := statusListY; y < g.footerY; y++ {
		if i := m.statusAt(g, y); i >= 0 {
			clique(5, y)
			if s.sel != i || !s.open {
				t.Fatalf("clique na linha %d: sel %d, quer %d", y, s.sel, i)
			}
			if !strings.Contains(strings.Join(strings.Split(tela(m), "\n")[max(0, y-2):y+3], "\n"), firstName(nome())) {
				t.Fatalf("a linha %d não é de %s", y, nome())
			}
		}
	}
}

// Tela baixa: a lista rola com a seleção e com a roda.
func TestStatusListaRola(t *testing.T) {
	m, _ := modeloDemo(t, 70, 16, false)
	runCmd(m, m.toggleStatus())
	s := m.stories
	for range 10 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if s.sel != len(s.groups)-1 || s.offset == 0 || !strings.Contains(tela(m), "Oficina do Zé") {
		t.Fatalf("sel %d offset %d\n%s", s.sel, s.offset, tela(m))
	}
	for range 10 {
		m.Update(tea.MouseWheelMsg{X: 3, Y: 8, Button: tea.MouseWheelUp})
	}
	if s.offset != 0 || s.sel != len(s.groups)-1 || !strings.Contains(tela(m), "Meu status") {
		t.Fatalf("roda: offset %d", s.offset)
	}
}

func TestMeuStatusQuemViuEApagar(t *testing.T) {
	m, srv := modeloDemo(t, 120, 36, false)
	runCmd(m, m.toggleStatus())
	m.stories.sel = 0
	runCmd(m, m.openStatusPerson())
	if s := tela(m); !strings.Contains(s, "👁 2") || !strings.Contains(s, "café e código") {
		t.Fatalf("o seu:\n%s", s)
	}
	runCmd(m, m.keyStatus("r"))
	if m.form != nil {
		t.Fatal("responder ao próprio status")
	}
	runCmd(m, m.keyStatus("v"))
	if m.popup == nil || !strings.Contains(m.popup.title, "2 viram") || !strings.Contains(m.popup.opts[0].label, "Bia Costa") {
		t.Fatalf("quem viu: %+v", m.popup)
	}
	m.popup = nil
	runCmd(m, m.keyStatus("alt+d"))
	if m.popup == nil || m.popup.sel != 1 {
		t.Fatalf("apagar sem perguntar: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("enter")) // Cancelar
	if demo.LastSent(srv).Op == ipc.OpDelStatus {
		t.Fatal("apagou no cancelar")
	}
	runCmd(m, m.keyStatus("alt+d"))
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpDelStatus || got.Msg != "st0" {
		t.Fatalf("apagar: %+v", got)
	}
	if g := m.stories.groups[0]; !g.mine || len(g.items) != 0 || m.stories.open {
		t.Fatalf("depois de apagar: %+v", g)
	}
	if !strings.Contains(tela(m), "publicar") {
		t.Fatal("Meu status vazio não oferece publicar")
	}
	// Apagar, v e r dos outros não valem.
	m.stories.sel = 1
	runCmd(m, m.openStatusPerson())
	for _, k := range []string{"v", "alt+d"} {
		runCmd(m, m.keyStatus(k))
		if m.popup != nil {
			t.Fatalf("%s no status de outra pessoa", k)
		}
	}
}

// f: a foto escolhida pede legenda, mostra a audiência e só então publica.
func TestPublicarFoto(t *testing.T) {
	m, srv := modeloDemo(t, 120, 36, false)
	foto := filepath.Join(t.TempDir(), "praia.png")
	os.WriteFile(foto, []byte("x"), 0o600)
	// Seletor que volta depois de sair da seção: nada acontece.
	m.Update(statusPickedMsg{foto})
	if m.form != nil || m.attach != nil {
		t.Fatal("publicaria fora da seção")
	}
	runCmd(m, m.toggleStatus())
	m.Update(statusPickedMsg{foto})
	if m.form == nil || m.form.title != "Status: praia.png" {
		t.Fatalf("legenda: %+v", m.form)
	}
	m.form.fields[0].in.SetValue("sol")
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.popup == nil || !strings.Contains(m.popup.title, "praia.png") {
		t.Fatalf("confirmação: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("esc"))
	if demo.LastSent(srv).Op == ipc.OpPostStatus {
		t.Fatal("publicou no esc")
	}
	m.Update(tea.PasteMsg{Content: foto}) // arrastada para a janela
	m.form.fields[0].in.SetValue("sol")
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEnter}))
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpPostStatus || got.Path != foto || got.Text != "sol" {
		t.Fatalf("publicar: %+v", got)
	}
}

// O seletor da foto do grupo, cancelado, não pode desviar o próximo arquivo.
func TestSeletorNaoDesviaOArquivo(t *testing.T) {
	m, d := modeloAnotado(t)
	c, _ := m.chatByJID("ana@s.whatsapp.net")
	m.open(c)
	arq := filepath.Join(t.TempDir(), "doc.txt")
	os.WriteFile(arq, []byte("x"), 0o600)
	d.limpar()
	_, cmd := m.Update(groupPhotoMsg{"g@g.us", arq})
	rodar(m, cmd)
	_, cmd = m.Update(chosenMsg{arq})
	rodar(m, cmd)
	if n := len(slices.DeleteFunc(d.ops(), func(op string) bool { return op != ipc.OpGroupSet })); n != 1 || m.attach == nil {
		t.Fatalf("pedidos: %v anexo: %v", d.ops(), m.attach)
	}
}

func TestAudienciaPorExtenso(t *testing.T) {
	for want, a := range map[string]ipc.Audience{
		"todos os seus contatos (312 pessoas)":   {Kind: "contacts", Count: 312},
		"seus contatos, menos 2 (310 pessoas)":   {Kind: "blacklist", Count: 310, Excluded: 2},
		"só 1 pessoa, as escolhidas no celular":  {Kind: "whitelist", Count: 1},
		"só 5 pessoas, as escolhidas no celular": {Kind: "whitelist", Count: 5},
		"7 pessoas": {Kind: "novo_tipo", Count: 7},
	} {
		if got := audienceText(a); got != want {
			t.Errorf("%+v: %q, quer %q", a, got, want)
		}
	}
}

func TestCoresDoStatusDaoContraste(t *testing.T) {
	if _, _, ok := statusColors(0, 0xFFFFFFFF); ok {
		t.Fatal("sem fundo, vale o tema")
	}
	for _, bg := range []uint32{0xFF128C7E, 0xFFFFD279, 0xFFFFFFFF, 0xFF000000, 0xFF7F66FF, 0xFF808080, 0xFFFFFF00, 0xFF777777} {
		for _, fg := range []uint32{0, 0xFFFFFFFF, 0xFF000000, bg} {
			b, f, ok := statusColors(bg, fg)
			if !ok {
				t.Fatal("ignorou a cor")
			}
			toARGB := func(c interface{ RGBA() (r, g, b, a uint32) }) uint32 {
				r, g, b, _ := c.RGBA()
				return r>>8<<16 | g>>8<<8 | b>>8
			}
			if c := contrast(toARGB(b), toARGB(f)); c < statusContrast {
				t.Errorf("fundo %08x texto %08x: contraste %.2f", bg, fg, c)
			}
		}
	}
	// A cor pedida vale quando dá para ler.
	if _, f, _ := statusColors(0xFF000000, 0xFFFFD279); fmt.Sprint(f) != fmt.Sprint(hexColor(0xFFFFD279)) {
		t.Error("trocou uma cor legível")
	}
}

// Foto sem arquivo: carregando, erro, enter tenta de novo.
func TestStatusCarregandoEErro(t *testing.T) {
	m, d := modeloAnotado(t)
	x := stMsg("a1", "ana", 1, false)
	x.Kind, x.Text, x.HasRaw = "image", "[imagem] legenda", true
	y := stMsg("b1", "bia", 2, true)
	y.Kind, y.Text, y.HasRaw = "video", "[vídeo 0:09]", true
	m.Update(statusesMsg{x, y})
	m.toggleStatus()
	m.stories.sel = 1
	d.limpar()
	cmd := m.showStatus(0)
	if s := tela(m); !strings.Contains(s, "carregando…") || !strings.Contains(s, "legenda") {
		t.Fatalf("sem mídia:\n%s", s)
	}
	_ = cmd
	m.Update(statusMediaMsg{id: "a1", err: fmt.Errorf("expirou")})
	if s := tela(m); !strings.Contains(s, "expirou") || !strings.Contains(s, "enter tenta de novo") {
		t.Fatalf("erro:\n%s", s)
	}
	d.limpar()
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	rodar(m, cmd)
	if !slices.Contains(d.ops(), ipc.OpMedia) || m.stories.idx != 0 {
		t.Fatalf("enter não tentou de novo: %v", d.ops())
	}
	// Vídeo não baixa sozinho; ctrl+o baixa.
	d.limpar()
	m.stories.sel = 2
	rodar(m, m.showStatus(0))
	if slices.Contains(d.ops(), ipc.OpMedia) {
		t.Fatal("baixou o vídeo sem pedir")
	}
	if s := tela(m); !strings.Contains(s, "0:09") {
		t.Fatalf("vídeo:\n%s", s)
	}
	go m.openStatusMedia()() // o resultado abriria o player; só interessa o pedido
	for range 100 {
		if slices.Contains(d.ops(), ipc.OpMedia) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("ctrl+o não baixou")
}

// Mensagem que chega com a seção aberta não vira lida; ao voltar, vira.
func TestStatusNaoMarcaAConversaComoLida(t *testing.T) {
	m, d := modeloAnotado(t)
	c, _ := m.chatByJID("ana@s.whatsapp.net")
	rodar(m, m.open(c))
	m.toggleStatus()
	d.limpar()
	rodar(m, evento(m, ipc.EvMessage, ipc.Message{ID: "n", Chat: c.JID, Sender: c.JID, TS: 99, Kind: "text", Text: "oi"}))
	c.Unread = 1
	rodar(m, evento(m, ipc.EvChat, c))
	rodar(m, func() tea.Msg { return tea.FocusMsg{} })
	if slices.Contains(d.ops(), ipc.OpRead) {
		t.Fatal("marcou como lida uma conversa escondida")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	rodar(m, cmd)
	if !slices.Contains(d.ops(), ipc.OpRead) {
		t.Fatal("voltou para a conversa e ela continuou não lida")
	}
}

func TestSilenciadosForaDoContador(t *testing.T) {
	a, b, c := stMsg("a", "ana", 3, false), stMsg("b", "bia", 2, false), stMsg("c", "caio", 1, true)
	b.StatusMuted = true
	gs := groupStatuses([]ipc.Message{a, b, c}, "eu@s.whatsapp.net")
	var got []string
	for _, g := range gs {
		got = append(got, g.section()+":"+g.key())
	}
	if strings.Join(got, " ") != ":eu Recentes:ana Vistos:caio Silenciados:bia" || statusNew(gs) != 1 {
		t.Fatalf("%v novos=%d", got, statusNew(gs))
	}
}

// Ver tudo com → passa por todos os não vistos, mesmo com a lista recarregando
// e as pessoas virando "vistas" no meio.
func TestVerTudoNaoPulaNinguem(t *testing.T) {
	m, _ := modeloDemo(t, 120, 36, false)
	runCmd(m, m.toggleStatus())
	var vistos []string
	runCmd(m, m.openStatusPerson())
	for range 10 {
		it, ok := m.stories.item()
		if !ok {
			break
		}
		vistos = append(vistos, it.ID)
		runCmd(m, m.loadStatuses()) // o daemon já conta este como visto
		runCmd(m, m.keyStatus("right"))
	}
	if got := strings.Join(vistos, " "); got != "st2 st3 st4 st1 st5" {
		t.Fatalf("ordem: %s", got)
	}
	// Fechando, a lista se arruma de novo.
	if s := tela(m); strings.Contains(s, "Recentes") || m.statusNew != 0 {
		t.Fatalf("depois de ver tudo:\n%s", s)
	}
}
