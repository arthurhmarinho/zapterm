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

	"github.com/arthurhmarinho/zapterm/internal/config"
	"github.com/arthurhmarinho/zapterm/internal/demo"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Desenha a TUI contra o daemon de demonstração (dados fictícios): serve de
// teste de layout sem depender de conta nenhuma. ZAPTERM_SHOW=1 imprime.
func TestTelaDemo(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	m.Update(m.loadStatus()())
	c := m.list[0]
	m.active, m.activeChat, m.focus = c.JID, c, paneChat
	m.layout()
	m.Update(m.loadMessages(c.JID, 0)())
	screen := ansi.Strip(m.View().Content)
	if os.Getenv("ZAPTERM_SHOW") != "" {
		t.Log("\n" + screen)
	}
	for _, want := range []string{"Você (demonstração)", "Marina Alves", "Trilha de sábado", "Arquivadas",
		"Mensagem apagada", "editada", "fechado, te vejo lá!", "👍"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q na tela", want)
		}
	}
}

func TestAcoesNaMensagem(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	c := m.list[0]
	m.active, m.activeChat, m.focus = c.JID, c, paneChat
	m.layout()
	m.Update(m.loadMessages(c.JID, 0)())
	alt := func(r rune) { m.Update(tea.KeyPressMsg{Code: r, Mod: tea.ModAlt}) }

	// A última mensagem é sua e recente: editar põe o texto na caixa.
	alt('e')
	if m.editing == nil || m.input.Value() != "fechado, te vejo lá!" {
		t.Fatalf("editar: %v %q", m.editing, m.input.Value())
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Editando mensagem") {
		t.Fatal("painel de edição não apareceu")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.editing != nil || m.input.Value() != "" {
		t.Fatal("esc não cancelou a edição")
	}

	// Apagar pergunta para quem (a sua, recente: as duas opções).
	alt('d')
	if m.popup == nil || len(m.popup.opts) != 3 || m.popup.opts[1].label != "Apagar para todos" {
		t.Fatalf("apagar: %+v", m.popup)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Apagar mensagem?") {
		t.Fatal("pergunta não aparece")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.popup != nil {
		t.Fatal("esc não fechou a pergunta")
	}

	// Menu da mensagem: só o que vale (a sua, de texto, recente).
	alt('.')
	var labels []string
	for _, o := range m.popup.opts {
		labels = append(labels, o.label)
	}
	if got := strings.Join(labels, ","); got != "Responder,Reagir,Copiar,Editar,Encaminhar,Fixar…,Favoritar,Dados da mensagem,Apagar…" {
		t.Fatalf("menu: %s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Apagar para mim: some na hora, alt+z devolve.
	n := len(m.msgs)
	alt('d')
	m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if len(m.msgs) != n-1 || m.pendingDel == nil {
		t.Fatal("apagar para mim não tirou a mensagem")
	}
	alt('z')
	if len(m.msgs) != n || m.msgs[n-1].ID != "m7" {
		t.Fatal("alt+z não devolveu a mensagem")
	}

	// Encaminhar abre a busca.
	alt('w')
	if m.forwarding == nil || !m.searching {
		t.Fatal("encaminhar não abriu a busca")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.forwarding != nil {
		t.Fatal("esc não cancelou o encaminhamento")
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyF1})
	if !m.help || !strings.Contains(ansi.Strip(m.View().Content), "para mim ou para todos") {
		t.Fatal("ajuda não abriu")
	}
}

// "@ra" num grupo abre a lista, tab marca o Rafa e o envio leva o número
// no texto e o JID na lista de marcados, como o WhatsApp espera.
func TestMencaoEmGrupo(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	g, _ := m.chatByJID("120000000000000001@g.us")
	m.active, m.activeChat, m.focus = g.JID, g, paneChat
	m.layout()
	typ := func(s string) {
		for _, r := range s {
			_, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			runCmd(m, cmd)
		}
	}
	typ("valeu @ra")
	if !m.mention.open || m.mention.list[0].Name != "Rafa" {
		t.Fatalf("lista de menção: %+v", m.mention)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.input.Value() != "valeu @Rafa " {
		t.Fatalf("inserção: %q", m.input.Value())
	}
	typ("!")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCmd(m, cmd)
	sent := demo.LastSent(srv)
	if sent.Text != "valeu @5511900000010 !" || len(sent.Mentions) != 1 || sent.Mentions[0] != "5511900000010@s.whatsapp.net" {
		t.Fatalf("enviado: %+v", sent)
	}
}

// runCmd executa os comandos (e lotes) que pedem ao daemon, devolvendo as
// respostas ao modelo; ignora os que esperam eventos ou tempo.
func runCmd(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		switch v := msg.(type) {
		case tea.BatchMsg:
			for _, c := range v {
				runCmd(m, c)
			}
		case nil:
		default:
			_, next := m.Update(v)
			runCmd(m, next)
		}
	case <-time.After(300 * time.Millisecond):
	}
}

func TestMenuDoChat(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	if !m.list[0].Pinned {
		t.Fatal("a primeira da demonstração devia estar fixada")
	}
	m.Update(tea.KeyPressMsg{Code: 'm', Mod: tea.ModAlt})
	if m.menu == nil || m.menu.opts[0].action != "unpin" {
		t.Fatalf("menu: %+v", m.menu)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Desafixar") {
		t.Fatal("menu não apareceu na tela")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	runCmd(m, cmd)
	if m.menu != nil || !strings.Contains(m.flash, "desafixado") {
		t.Fatalf("ação: menu=%v flash=%q", m.menu, m.flash)
	}
}

// Busca no texto: o resultado entra na lista e abrir pula para a mensagem.
func TestBuscaNoTexto(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	for _, r := range "endere" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	_, cmd := m.Update(searchTickMsg{query: "endere"}) // a pausa na digitação
	runCmd(m, cmd)
	idx := -1
	for i, c := range m.list {
		if strings.HasPrefix(c.JID, hitMarker) {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("resultado não entrou na lista: %+v", m.list)
	}
	m.cursor = idx
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCmd(m, cmd)
	if m.active != "5511900000001@s.whatsapp.net" || m.sel() < 0 || !strings.Contains(m.msgs[m.sel()].Text, "endereço") {
		t.Fatalf("não pulou para a mensagem: ativo=%s sel=%d", m.active, m.sel())
	}
}

func TestPerfil(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	g, _ := m.chatByJID("120000000000000001@g.us")
	m.active, m.activeChat, m.focus = g.JID, g, paneChat
	m.layout()

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'i', Mod: tea.ModAlt})
	runCmd(m, cmd)
	screen := ansi.Strip(m.View().Content)
	for _, want := range []string{"Dados do grupo", "Grupo · 3 participantes", "Levar água", "Participantes (3)", "admin", "Mídia, links e docs"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q no perfil", want)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.profileOpen {
		t.Fatal("esc não fechou o perfil")
	}
	geo := m.geom()
	_, cmd = m.Update(tea.MouseClickMsg{X: geo.chatX + 10, Y: 1, Button: tea.MouseLeft})
	runCmd(m, cmd)
	if !m.profileOpen || m.profile == nil {
		t.Fatal("clique no cabeçalho não abriu o perfil")
	}
}

// [keys] do config: alt+r passa a responder e ctrl+r para de responder.
func TestAtalhoTrocadoPeloConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	os.MkdirAll(filepath.Join(dir, "zapterm"), 0o700)
	os.WriteFile(filepath.Join(dir, "zapterm", "config.toml"), []byte("[keys]\nreply = \"alt+r\"\n"), 0o600)
	if err := applyConfig(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cfg = config.Defaults() })

	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	c := m.list[0]
	m.active, m.activeChat, m.focus = c.JID, c, paneChat
	m.layout()
	m.Update(m.loadMessages(c.JID, 0)())

	m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if m.replyTo != nil {
		t.Fatal("ctrl+r ainda responde depois de trocado")
	}
	m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModAlt})
	if m.replyTo == nil {
		t.Fatal("alt+r não respondeu")
	}
	if !strings.Contains(ansi.Strip(m.viewFooter()), "alt+r responder") {
		t.Fatalf("rodapé não mostra o atalho novo: %q", ansi.Strip(m.viewFooter()))
	}
}

// O texto meio escrito fica na conversa em que foi escrito.
func TestRascunhoPorConversa(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	a, b := m.list[0], m.list[1]
	runCmd(m, m.open(a))
	m.input.SetValue("meio escrito")
	runCmd(m, m.open(b))
	if v := m.input.Value(); v != "" {
		t.Fatalf("rascunho vazou para outra conversa: %q", v)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Rascunho: meio escrito") {
		t.Error("a lista não mostra o rascunho")
	}
	runCmd(m, m.open(a))
	if v := m.input.Value(); v != "meio escrito" {
		t.Fatalf("rascunho não voltou: %q", v)
	}
	if m.draftText(a.JID) != "" {
		t.Error("conversa aberta não deve aparecer como rascunho")
	}
}

// Cartões (evento, enquete, localização), selo de encaminhada e lista.
func TestCartoes(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 70})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	var trilha ipc.Chat
	for _, c := range m.chats {
		if strings.HasPrefix(c.Name, "Trilha") {
			trilha = c
		}
	}
	runCmd(m, m.open(trilha))
	screen := ansi.Strip(m.View().Content)
	if os.Getenv("ZAPTERM_SHOW") != "" {
		t.Log("\n" + screen)
	}
	for _, want := range []string{"Trilha do Pico", "sáb, 22/11 às 06:00", "Quem precisa de carona?", "○ Tenho carro", "3 votos",
		"Encaminhada", "Portaria do parque", "ctrl+o abre o mapa", "• protetor", "▎ alguém leva protetor?"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q", want)
		}
	}
}

func TestGaleria(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	runCmd(m, m.openProfile())
	runCmd(m, m.keyProfile("enter"))
	if m.gallery == nil {
		t.Fatal("enter no perfil não abriu a galeria")
	}
	runCmd(m, m.keyGallery("tab"))
	runCmd(m, m.keyGallery("tab"))
	runCmd(m, m.keyGallery("tab")) // fotos → vídeos → docs → links
	screen := ansi.Strip(m.View().Content)
	if os.Getenv("ZAPTERM_SHOW") != "" {
		t.Log("\n" + screen)
	}
	for _, want := range []string{"Mídia, links e docs", "Links 1", "museu.exemplo.org/agenda", "Marina Alves ·"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q", want)
		}
	}
	runCmd(m, m.keyGallery("esc"))
	if m.gallery != nil || !m.profileOpen {
		t.Error("esc deveria voltar ao perfil")
	}
}

func TestVotarNaEnquete(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 70})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("120000000000000001@g.us", "Trilha")))
	idx := -1
	for i, x := range m.msgs {
		if x.ID == "t6" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("enquete não carregou")
	}
	screen := ansi.Strip(m.View().Content)
	for _, want := range []string{"3 votos · uma opção · ctrl+o vota", "██"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q no placar", want)
		}
	}
	runCmd(m, m.openMedia(idx))
	if m.voting == nil {
		t.Fatal("ctrl+o não abriu o painel")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "espaço marca · enter vota") {
		t.Error("painel não aparece")
	}
	runCmd(m, m.keyPoll("1"))
	runCmd(m, m.keyPoll("3")) // uma opção só: o 3 troca o 1
	runCmd(m, m.keyPoll("enter"))
	got := demo.LastSent(srv)
	if got.Op != ipc.OpPollVote || got.Msg != "t6" || len(got.Options) != 1 || got.Options[0] != "Tenho carro" {
		t.Fatalf("voto enviado: %+v", got)
	}
	if m.voting != nil {
		t.Error("painel deveria fechar")
	}
}

func TestNavegacao(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 70})
	m.Update(m.loadChats()())
	comContaDemo(t, m)

	// Divisor: 4 não lidas na trilha → antes da t5 (t3 é sua e não conta).
	var trilha ipc.Chat
	for _, c := range m.list {
		if strings.HasPrefix(c.Name, "Trilha") {
			trilha = c
		}
	}
	runCmd(m, m.open(trilha))
	if m.unreadID != "t5" {
		t.Fatalf("divisor antes de %q, queria t5", m.unreadID)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "4 mensagens não lidas") {
		t.Error("divisor não aparece")
	}

	// alt+↓ / alt+↑ andam pela lista; alt+n acha a próxima não lida.
	i := 0
	for j, c := range m.list {
		if c.JID == trilha.JID {
			i = j
		}
	}
	runCmd(m, m.switchChat(1))
	if m.active != m.list[i+1].JID {
		t.Fatal("alt+↓ não abriu a conversa de baixo")
	}
	runCmd(m, m.switchChat(-1))
	if m.active != trilha.JID {
		t.Fatal("alt+↑ não voltou")
	}
	runCmd(m, m.nextUnread())
	if c, _ := m.chatByJID(m.active); c.Unread == 0 || c.Muted || c.JID == trilha.JID {
		t.Fatalf("alt+n abriu %q", c.Name)
	}

	// ctrl+f: busca só nesta conversa e seleciona o achado.
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	runCmd(m, m.openFind())
	m.finding.input.SetValue("almoçar")
	runCmd(m, m.keyFind(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if len(m.finding.hits) != 1 || m.sel() < 0 || m.msgs[m.sel()].ID != "m3" {
		t.Fatalf("achados %d, seleção %d", len(m.finding.hits), m.sel())
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "1 de 1") {
		t.Error("barra da busca sem a contagem")
	}
	runCmd(m, m.keyFind(tea.KeyPressMsg{Code: tea.KeyEscape}))
	if m.finding != nil {
		t.Error("esc não fechou a busca")
	}
}

func TestEditarUltima(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	runCmd(m, m.editLast())
	if m.editing == nil || m.editing.ID != "m7" || m.input.Value() != "fechado, te vejo lá!" {
		t.Fatalf("ctrl+↑ editando %+v", m.editing)
	}
}

func TestResponderEmPrivado(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	const grupo = "120000000000000001@g.us"
	runCmd(m, m.open(m.chatFor(grupo, "Trilha")))
	for i, x := range m.msgs {
		if x.ID == "t1" {
			m.msgSel = i
		}
	}
	runCmd(m, m.openMsgMenu())
	if m.popup.opts[1].label != "Responder em privado a Rafa" {
		t.Fatalf("menu: %q", m.popup.opts[1].label)
	}
	runCmd(m, m.keyPopup("2"))
	if m.active == grupo || m.replyTo == nil || m.replyTo.ID != "t1" {
		t.Fatalf("ativo %q, resposta %+v", m.active, m.replyTo)
	}
	if got := replyRefFor(m.replyTo, m.active); got != grupo+"|t1" {
		t.Fatalf("referência %q", got)
	}
}

func TestFavoritas(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	for i, x := range m.msgs {
		if x.ID == "m3" {
			m.msgSel = i
		}
	}
	runCmd(m, m.toggleStar())
	if m.flash != "mensagem favoritada" {
		t.Fatalf("flash %q", m.flash)
	}
	runCmd(m, m.setTab(tabStarred))
	if len(m.list) != 1 || !strings.HasPrefix(m.list[0].Name, "★ Marina") {
		t.Fatalf("lista de favoritas: %+v", m.list)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Dá pra gente almoçar") {
		t.Error("a favorita não aparece na lista")
	}
	m.msgs = nil
	runCmd(m, m.open(m.list[0]))
	if m.sel() < 0 || m.msgs[m.sel()].ID != "m3" {
		t.Fatal("enter na favorita não pulou para a mensagem")
	}
}

func TestFixarMensagem(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	chat := "5511900000001@s.whatsapp.net"
	runCmd(m, m.open(m.chatFor(chat, "Marina")))
	for i, x := range m.msgs {
		if x.ID == "m3" {
			m.msgSel = i
		}
	}
	vpBefore := m.geom().vpH
	runCmd(m, m.openMsgMenu())
	idx := -1
	for i, o := range m.popup.opts {
		if o.label == "Fixar…" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("menu sem Fixar…")
	}
	runCmd(m, m.keyPopup(fmt.Sprint(idx+1)))
	runCmd(m, m.keyPopup("2"))  // 7 dias
	runCmd(m, m.loadPins(chat)) // (o EvPins chega pelo canal de eventos)
	if len(m.pins) != 1 || m.pins[0].ID != "m3" {
		t.Fatalf("fixadas: %+v", m.pins)
	}
	if m.geom().vpH != vpBefore-1 {
		t.Error("a faixa não ganhou sua linha")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Marina Alves: Umas 15h") {
		t.Error("faixa da fixada não aparece")
	}
	m.msgSel = -1
	runCmd(m, m.jumpPin())
	if m.sel() < 0 || m.msgs[m.sel()].ID != "m3" {
		t.Fatal("alt+p não pulou para a fixada")
	}
}

func TestDadosDaMensagem(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	runCmd(m, m.openMsgInfo(m.msgs[len(m.msgs)-1]))
	screen := ansi.Strip(m.View().Content)
	for _, want := range []string{"Dados da mensagem", "Lida por (1)", "Reações (1)", "👍"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q", want)
		}
	}
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.msgInfo != nil {
		t.Error("tecla não fechou")
	}
}

func TestSelecaoEEncaminharParaVarios(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	shift := func(code rune) { m.Update(tea.KeyPressMsg{Code: code, Mod: tea.ModShift}) }
	shift(tea.KeyUp)
	shift(tea.KeyUp)
	// m7, m6 e m5, mas a m5 é "mensagem apagada": fica de fora.
	if got := len(m.selectedMsgs()); got != 2 {
		t.Fatalf("selecionadas: %d", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "2 selecionadas") {
		t.Error("rodapé sem a contagem")
	}
	runCmd(m, m.startForward())
	if len(m.forwarding) != 2 || !m.searching {
		t.Fatal("encaminhar não pegou a seleção")
	}
	m.toggleTarget(m.chatFor("5511900000002@s.whatsapp.net", "Diego"))
	m.toggleTarget(m.chatFor("5511900000003@s.whatsapp.net", "Bia"))
	runCmd(m, m.sendForward())
	got := demo.LastSent(srv)
	if got.Op != ipc.OpForward || got.Chat != "5511900000003@s.whatsapp.net" || got.Msg != "m7" {
		t.Fatalf("último encaminhamento: %+v", got)
	}
	if m.forwarding != nil || m.selAnchor >= 0 {
		t.Error("estado não foi limpo")
	}
	// Seta sem shift desfaz a seleção.
	shift(tea.KeyUp)
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if _, _, ok := m.selRange(); ok {
		t.Error("seta sem shift não desfez")
	}
}

func TestMenuDoChatNovasOpcoes(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	bia, _ := m.chatByJID("5511900000003@s.whatsapp.net")
	m.openChatMenu(bia)
	pick := func(label string) {
		t.Helper()
		for i, o := range m.menu.opts {
			if o.label == label {
				runCmd(m, m.runMenu(i))
				return
			}
		}
		t.Fatalf("menu sem %q", label)
	}
	pick("Mensagens temporárias…")
	if m.popup == nil || len(m.popup.opts) != 4 {
		t.Fatal("prazos não apareceram")
	}
	runCmd(m, m.keyPopup("2"))
	if got := demo.LastSent(srv); got.Text != "ephemeral:604800" {
		t.Fatalf("temporárias: %+v", got)
	}
	m.openChatMenu(bia)
	pick("Bloquear…")
	if m.popup == nil || !strings.Contains(m.popup.title, "Bloquear Bia Costa?") {
		t.Fatal("bloquear sem confirmação")
	}
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Text != "block" {
		t.Fatalf("bloquear: %+v", got)
	}
	trilha, _ := m.chatByJID("120000000000000001@g.us")
	m.openChatMenu(trilha)
	pick("Sair do grupo…")
	if m.popup == nil || m.popup.opts[0].label != "Sair do grupo" {
		t.Fatal("sair sem confirmação")
	}
}

func TestParticipanteNoPerfil(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("120000000000000001@g.us", "Trilha")))
	runCmd(m, m.openProfile())
	runCmd(m, m.keyProfile("down"))
	if m.memberSel != 0 {
		t.Fatalf("seleção %d", m.memberSel)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "alt+c link de convite") {
		t.Error("perfil sem a dica dos participantes")
	}
	runCmd(m, m.keyProfile("enter"))
	var labels []string
	for _, o := range m.popup.opts {
		labels = append(labels, o.label)
	}
	if got := strings.Join(labels, ","); got != "Conversar com Rafa,Tirar de admin,Remover do grupo…,Cancelar" {
		t.Fatalf("menu: %s", got)
	}
	runCmd(m, m.keyPopup("2"))
	if got := demo.LastSent(srv); got.Op != ipc.OpGroupMember || got.Text != "demote" || got.Msg != "100000000000005@lid" {
		t.Fatalf("enviado: %+v", got)
	}
	runCmd(m, m.keyProfile("enter"))
	runCmd(m, m.keyPopup("1"))
	if m.profileOpen || m.active != "5511900000005@s.whatsapp.net" {
		t.Fatalf("conversar: ativo %q", m.active)
	}
}

func TestCriarEnqueteEventoContato(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	const chat = "120000000000000001@g.us"
	runCmd(m, m.open(m.chatFor(chat, "Trilha")))
	typeText := func(s string) {
		for _, r := range s {
			m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	key := func(code rune, mod tea.KeyMod) { runCmd(m, m.onKey(tea.KeyPressMsg{Code: code, Mod: mod})) }

	// "/enq" mostra o comando; enter abre o formulário.
	typeText("/enq")
	if !m.slash.open || m.slash.list[0].name != "enquete" {
		t.Fatalf("comandos: %+v", m.slash)
	}
	key(tea.KeyEnter, 0)
	if m.form == nil || !m.form.poll {
		t.Fatal("formulário da enquete não abriu")
	}
	typeText("Pizza ou hambúrguer?")
	key(tea.KeyEnter, 0)
	typeText("Pizza")
	key(tea.KeyEnter, 0)
	typeText("Hambúrguer")
	key(tea.KeyEnter, 0) // cria a opção 3
	typeText("Os dois")
	if len(m.form.fields) != 4 {
		t.Fatalf("campos: %d", len(m.form.fields))
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Nova enquete") {
		t.Error("formulário não aparece")
	}
	key('t', tea.ModAlt) // várias respostas
	key(tea.KeyEnter, tea.ModAlt)
	got := demo.LastSent(srv)
	if got.Op != ipc.OpSendPoll || got.Text != "Pizza ou hambúrguer?" || strings.Join(got.Options, ",") != "Pizza,Hambúrguer,Os dois" || got.Seconds != 0 {
		t.Fatalf("enquete: %+v", got)
	}

	// Evento pelo clipe (alt+f → Evento).
	runCmd(m, m.openAttachMenu())
	for i, o := range m.popup.opts {
		if o.label == "Criar um evento" {
			runCmd(m, m.keyPopup(fmt.Sprint(i+1)))
		}
	}
	if m.form == nil || m.form.title != "Novo evento" {
		t.Fatal("formulário do evento não abriu pelo clipe")
	}
	typeText("Trilha do Pico")
	key(tea.KeyEnter, 0)
	typeText("29/11")
	key(tea.KeyEnter, 0)
	typeText("06:30")
	key(tea.KeyEnter, tea.ModAlt)
	got = demo.LastSent(srv)
	want := time.Date(time.Now().Year(), 11, 29, 6, 30, 0, 0, time.Local).UnixMilli()
	if got.Op != ipc.OpSendEvent || got.Text != "Trilha do Pico" || got.Before != want {
		t.Fatalf("evento: %+v", got)
	}

	// Contato: a busca escolhe a pessoa.
	runCmd(m, m.pickContact())
	m.search.SetValue("Bia")
	m.applyFilter()
	runCmd(m, m.keySearch(tea.KeyPressMsg{Code: tea.KeyEnter}))
	got = demo.LastSent(srv)
	if got.Op != ipc.OpSendContact || got.Msg != "5511900000003@s.whatsapp.net" || got.Chat != chat {
		t.Fatalf("contato: %+v", got)
	}
}

func TestAdminConversaELinkDeConvite(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	const grupo = "120000000000000001@g.us"
	runCmd(m, m.open(m.chatFor(grupo, "Trilha")))
	if !m.admins[grupo] {
		t.Fatal("não soube que é admin")
	}
	for i, x := range m.msgs {
		if x.ID == "t1" {
			m.msgSel = i
		}
	}
	runCmd(m, m.openDeleteMenu())
	if m.popup.opts[1].label != "Apagar para todos (admin)" {
		t.Fatalf("apagar: %+v", m.popup.opts)
	}
	m.popup = nil

	// Apagar conversa pede confirmação.
	trilha, _ := m.chatByJID(grupo)
	m.openChatMenu(trilha)
	for i, o := range m.menu.opts {
		if o.label == "Apagar conversa…" {
			runCmd(m, m.runMenu(i))
		}
	}
	if m.popup == nil || !strings.Contains(m.popup.title, "Apagar a conversa com") {
		t.Fatal("apagar conversa sem confirmação")
	}
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpChatAction || got.Text != "delete" {
		t.Fatalf("apagar conversa: %+v", got)
	}

	// Limpar conversa também pede confirmação.
	m.openChatMenu(trilha)
	for i, o := range m.menu.opts {
		if o.label == "Limpar conversa…" {
			runCmd(m, m.runMenu(i))
		}
	}
	if m.popup == nil || !strings.Contains(m.popup.title, "Limpar a conversa com") {
		t.Fatal("limpar conversa sem confirmação")
	}
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpChatAction || got.Text != "clear" {
		t.Fatalf("limpar conversa: %+v", got)
	}

	// Link chat.whatsapp.com: mostra o grupo e entra.
	runCmd(m, m.openInviteLink("https://chat.whatsapp.com/ABCdef123"))
	if m.popup == nil || !strings.Contains(m.popup.title, "Corrida de domingo · 42 participantes") {
		t.Fatalf("prévia do grupo: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpJoinLink || m.active != "120000000000000009@g.us" {
		t.Fatalf("entrar: %+v, ativo %q", got, m.active)
	}
	if !isInviteLink("https://chat.whatsapp.com/X") || isInviteLink("https://whatsapp.com/") {
		t.Error("isInviteLink")
	}
	if qr := ansi.Strip(qrBox("https://chat.whatsapp.com/X")); !strings.Contains(qr, "▀") && !strings.Contains(qr, "█") {
		t.Error("QR vazio")
	}
}

func TestMencionarTodos(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("120000000000000001@g.us", "Trilha")))
	typ := func(s string) {
		for _, r := range s {
			_, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			runCmd(m, cmd)
		}
	}
	typ("bora @tod")
	if !m.mention.open || m.mention.list[0].Name != "todos" {
		t.Fatalf("lista: %+v", m.mention.list)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCmd(m, cmd)
	sent := demo.LastSent(srv)
	if sent.Text != "bora @todos" || len(sent.Mentions) != len(m.members[m.active]) || len(sent.Mentions) < 2 {
		t.Fatalf("enviado: %+v (membros %d)", sent, len(m.members[m.active]))
	}
}

func TestEnterQuebraLinha(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	cfg.Interface.EnterSends = false
	t.Cleanup(func() { cfg = config.Defaults() })
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("5511900000001@s.whatsapp.net", "Marina")))
	for _, r := range "oi" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.input.Value() != "oi\n" {
		t.Fatalf("enter: %q", m.input.Value())
	}
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}))
	if got := demo.LastSent(srv); got.Text != "oi\nx" {
		t.Fatalf("alt+enter enviou %q", got.Text)
	}
}

func TestCentralDeMidia(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	// Sem chat aberto: alt+g abre a galeria de todas as conversas.
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: 'g', Mod: tea.ModAlt}))
	if m.gallery == nil || !m.gallery.all() || !m.galleryShown() {
		t.Fatal("alt+g não abriu a central de mídia")
	}
	for range 3 {
		runCmd(m, m.keyGallery("tab")) // fotos → vídeos → docs → links
	}
	screen := ansi.Strip(m.View().Content)
	if os.Getenv("ZAPTERM_SHOW") != "" {
		t.Log("\n" + screen)
	}
	for _, want := range []string{"Central de mídia", "museu.exemplo.org/agenda", "Marina Alves ·"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q", want)
		}
	}
	// ctrl+g leva à conversa do item, mesmo sem chat aberto antes.
	runCmd(m, m.keyGallery("ctrl+g"))
	if m.gallery != nil || m.active != "5511900000001@s.whatsapp.net" {
		t.Fatalf("ctrl+g: galeria %v, chat %q", m.gallery, m.active)
	}
}

// abreEu monta a TUI contra o demo e abre a tela Eu com alt+y.
func abreEu(t *testing.T) (*model, *ipc.Server) {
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
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	m.Update(m.loadStatus()())
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: 'y', Mod: tea.ModAlt}))
	return m, srv
}

func eu(m *model) string { return ansi.Strip(m.View().Content) }

func TestTelaEu(t *testing.T) {
	m, _ := abreEu(t)
	if !m.meOpen || m.popup != nil {
		t.Fatal("alt+y não abriu a tela Eu no painel")
	}
	screen := eu(m)
	if os.Getenv("ZAPTERM_SHOW") != "" {
		t.Log("\n" + screen)
	}
	for _, want := range []string{"Eu   esc fecha", "Você (demonstração)", "+5511900000000", "no terminal",
		"Nome", "Recado", "Privacidade", "Novo grupo", "Novo canal", "Explorar canais", "Desconectar"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q na tela Eu", want)
		}
	}
	if m.meData == nil || m.meData.Photo == nil {
		t.Fatal("o demo devia mandar a foto")
	}
	if i := strings.Index(screen, "Desconectar"); i < strings.Index(screen, "Explorar canais") {
		t.Error("Desconectar devia ser o último item")
	}

	// ↑/↓ andam; o primeiro item é o Nome e acima dele fica a foto.
	key := func(c rune) { runCmd(m, m.onKey(tea.KeyPressMsg{Code: c})) }
	if m.meSel != 0 {
		t.Fatalf("começa em %d", m.meSel)
	}
	key(tea.KeyUp)
	if m.meSel != -1 || !strings.Contains(eu(m), "enter abre a foto") {
		t.Fatalf("↑ não foi para a foto: %d", m.meSel)
	}
	key(tea.KeyEnter)
	if m.viewing == nil || m.viewing.media.Path == "" {
		t.Fatal("enter na foto não abriu em tamanho cheio")
	}
	key(tea.KeyEscape)
	if m.viewing != nil || !m.meOpen {
		t.Fatal("esc devia fechar só a foto")
	}
	key(tea.KeyUp)
	if m.meSel != -1 {
		t.Fatal("↑ passou da foto")
	}
	for i := 0; i < 10; i++ {
		key(tea.KeyDown)
	}
	if m.meSel != 7 {
		t.Fatalf("↓ parou em %d, esperava o último (7)", m.meSel)
	}

	// Privacidade abre o menu com as 7 configurações; Visto por último → Ninguém.
	m.meSel = 3
	key(tea.KeyEnter)
	if m.popup == nil || len(m.popup.opts) != len(privacyItems) || len(m.popup.opts) != 7 {
		t.Fatalf("menu de privacidade: %+v", m.popup)
	}
	if !strings.Contains(eu(m), "Visto por último: Meus contatos") || !strings.Contains(eu(m), "Chamadas de desconhecidos: Tocam") {
		t.Error("o menu não mostra os valores atuais")
	}
	runCmd(m, m.keyPopup("1"))
	if m.popup == nil || m.popup.title != "Visto por último" {
		t.Fatalf("submenu: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("3"))
	m.meSel = 3
	key(tea.KeyEnter)
	if !strings.Contains(eu(m), "Visto por último: Ninguém") {
		t.Error("a privacidade não mudou")
	}
	key(tea.KeyEscape)

	// Nome: formulário flutuante sobre a tela.
	m.meSel = 0
	key(tea.KeyEnter)
	if m.form == nil || m.form.fields[0].in.Value() != "Você (demonstração)" {
		t.Fatal("o formulário do nome não abriu com o nome atual")
	}
	if !strings.Contains(eu(m), "Seu nome") {
		t.Error("o formulário não aparece sobre a tela Eu")
	}
	m.form.fields[0].in.SetValue("Arthur")
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !m.meOpen || !strings.Contains(eu(m), "Arthur") || strings.Contains(eu(m), "Você (demonstração)\n") {
		t.Errorf("o nome não mudou na tela:\n%s", eu(m))
	}
	if !strings.Contains(eu(m), fmt.Sprintf("%-17s%s", "Nome", "Arthur")) {
		t.Error("a linha do Nome não mudou")
	}

	// Recado também.
	m.meSel = 1
	key(tea.KeyEnter)
	if m.form == nil || m.form.fields[0].in.Value() != "no terminal" {
		t.Fatal("o formulário do recado não abriu com o recado atual")
	}
	key(tea.KeyEscape)

	// esc fecha a tela.
	key(tea.KeyEscape)
	if m.meOpen {
		t.Fatal("esc não fechou a tela Eu")
	}
}

func TestTelaEuPeloCliqueNoTopo(t *testing.T) {
	m, _ := abreEu(t)
	m.closeMe()
	g := m.geom()
	runCmd(m, m.onClick(tea.MouseClickMsg{X: 5, Y: g.titleY, Button: tea.MouseLeft}))
	if !m.meOpen {
		t.Fatal("clique no topo da lista não abriu a tela Eu")
	}
	_ = eu(m) // desenha uma vez para saber onde estão os itens
	// Clique em "Novo canal" abre o formulário.
	runCmd(m, m.onClick(tea.MouseClickMsg{X: g.chatX + 8, Y: m.meItemsY + 5, Button: tea.MouseLeft}))
	if m.form == nil || m.form.title != "Novo canal" {
		t.Fatalf("clique em Novo canal: meSel %d form %v", m.meSel, m.form)
	}
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEscape}))
	// Clique na seta de voltar fecha.
	runCmd(m, m.onClick(tea.MouseClickMsg{X: g.chatX + 3, Y: 0, Button: tea.MouseLeft}))
	if m.meOpen {
		t.Fatal("a seta de voltar não fechou")
	}
}

func TestEuAbreExplorarCanaisENovoGrupo(t *testing.T) {
	m, _ := abreEu(t)
	m.meSel = 6 // Explorar canais
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.meOpen || m.chans == nil {
		t.Fatalf("Explorar canais: meOpen %v chans %v", m.meOpen, m.chans)
	}
	m.chans = nil
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: 'y', Mod: tea.ModAlt}))
	m.meSel = 4 // Novo grupo
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.meOpen || m.newGroup == nil || !m.searching {
		t.Fatal("Novo grupo não abriu a escolha das pessoas")
	}
}

func TestDesconectarPelaTelaEu(t *testing.T) {
	m, srv := abreEu(t)
	key := func(c rune) { runCmd(m, m.onKey(tea.KeyPressMsg{Code: c})) }
	m.meSel = 7
	key(tea.KeyEnter)
	if m.popup == nil || !strings.Contains(m.popup.title, "Desconectar este computador?") ||
		!strings.Contains(m.popup.title, "As mensagens ficam guardadas aqui.") {
		t.Fatalf("sem confirmação: %+v", m.popup)
	}
	if got := demo.LastSent(srv); got.Op == ipc.OpLogout {
		t.Fatal("desconectou antes de confirmar")
	}
	if !strings.Contains(eu(m), "Aparelhos conectados no celular") {
		t.Error("a pergunta não aparece")
	}
	// Enter no padrão (Cancelar) não desconecta.
	key(tea.KeyEnter)
	if got := demo.LastSent(srv); got.Op == ipc.OpLogout || !m.meOpen {
		t.Fatalf("o padrão devia ser Cancelar: %+v", got)
	}
	// Confirmando, o daemon recebe OpLogout.
	m.meSel = 7
	key(tea.KeyEnter)
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpLogout {
		t.Fatalf("o daemon não recebeu o logout: %+v", got)
	}
	if m.meOpen {
		t.Error("a tela Eu continua aberta depois de desconectar")
	}
	// O daemon avisa; sem sessão a TUI cai na tela de login.
	m.Update(evMsg{cli: m.cli, f: ipc.Frame{Event: ipc.EvStatus, Data: []byte(`{"state":"logged_out"}`)}})
	m.Update(evMsg{cli: m.cli, f: ipc.Frame{Event: ipc.EvStatus, Data: []byte(`{"state":"pairing","pair":{"qr":"2@x"}}`)}})
	if s := eu(m); !strings.Contains(s, "entrar no WhatsApp") {
		t.Errorf("a tela de login não apareceu:\n%s", s)
	}
}

func TestEuSemFoto(t *testing.T) {
	m, _ := abreEu(t)
	me := *m.meData
	me.Photo = nil
	m.onMe(meMsg{&me, false})
	m.meSel = -1
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyUp}))
	if m.meSel != 0 {
		t.Fatalf("sem foto o ↑ não devia ir para a foto: %d", m.meSel)
	}
	if s := eu(m); !strings.Contains(s, "Você (demonstração)") || strings.Contains(s, "enter abre a foto") {
		t.Errorf("tela sem foto:\n%s", s)
	}
}

func TestCriarEAdministrarGrupo(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)

	// Eu → Novo grupo: marca Marina e Diego, alt+enter, nome, enter.
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: 'y', Mod: tea.ModAlt}))
	m.meSel = 4
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.newGroup == nil || !m.searching {
		t.Fatal("Novo grupo não abriu a escolha das pessoas")
	}
	for _, who := range []string{"Marina", "Diego"} {
		m.search.SetValue(who)
		m.applyFilter()
		runCmd(m, m.keySearch(tea.KeyPressMsg{Code: tea.KeyEnter}))
	}
	if s := ansi.Strip(m.View().Content); len(*m.newGroup) != 2 || !strings.Contains(s, "com: Marina, Diego (2)") {
		t.Fatalf("marcados: %+v", *m.newGroup)
	}
	runCmd(m, m.keySearch(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}))
	if m.form == nil || m.form.title != "Novo grupo" {
		t.Fatal("alt+enter não pediu o nome")
	}
	m.form.fields[0].in.SetValue("Churrasco")
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if got := demo.LastSent(srv); got.Op != ipc.OpNewGroup || got.Text != "Churrasco" || len(got.Options) != 2 {
		t.Fatalf("pedido: %+v", got)
	}
	if m.active != "120000000000000077@g.us" {
		t.Fatalf("o grupo novo não abriu: %q", m.active)
	}

	// Perfil da trilha → alt+e → "Só admins mandam mensagens".
	runCmd(m, m.open(m.chatFor("120000000000000001@g.us", "Trilha")))
	runCmd(m, m.openProfile())
	runCmd(m, m.keyProfile("alt+e"))
	if m.popup == nil || !strings.HasPrefix(m.popup.title, "Administrar") {
		t.Fatal("alt+e não abriu a administração")
	}
	idx := -1
	for i, o := range m.popup.opts {
		if o.label == "Só admins mandam mensagens: não" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("faltou a opção: %+v", m.popup.opts)
	}
	runCmd(m, m.keyPopup(fmt.Sprint(idx+1)))
	if got := demo.LastSent(srv); got.Op != ipc.OpGroupSet || got.Text != "announce" || got.Options[0] != "1" {
		t.Fatalf("pedido: %+v", got)
	}
	runCmd(m, m.keyProfile("alt+e"))
	if m.popup.opts[idx].label != "Só admins mandam mensagens: sim" {
		t.Errorf("o perfil não recarregou: %q", m.popup.opts[idx].label)
	}
	// Pedidos para entrar → Caio → Aprovar.
	m.popup = nil
	runCmd(m, m.keyProfile("alt+e"))
	runCmd(m, m.keyPopup(fmt.Sprint(len(m.popup.opts))))
	runCmd(m, m.keyPopup("1"))
	if m.popup == nil || m.popup.title != "Caio quer entrar" {
		t.Fatalf("pedido: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Text != "approve" || got.Options[0] != "100000000000009@lid" {
		t.Fatalf("aprovar: %+v", got)
	}
}

func TestListasDoCelular(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: '6', Mod: tea.ModAlt}))
	if m.popup == nil || m.popup.title != "Listas" || m.popup.opts[0].label != "Favoritas (1)" {
		t.Fatalf("alt+6: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("2")) // Trabalho
	if m.tab != tabLists || len(m.list) != 1 || m.list[0].Name != "Oficina do Zé" {
		t.Fatalf("filtro Trabalho: %+v", m.list)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "☰ Trab") {
		t.Error("o filtro não mostra o nome da lista")
	}
	// Menu do chat → Listas… → Trabalho põe a Marina na lista.
	marina, _ := m.chatByJID("5511900000001@s.whatsapp.net")
	m.openChatMenu(marina)
	idx := slices.IndexFunc(m.menu.opts, func(o menuOpt) bool { return o.action == "lists" })
	if idx < 0 {
		t.Fatal("faltou Listas… no menu do chat")
	}
	runCmd(m, m.runMenu(idx))
	if m.popup == nil || m.popup.opts[0].label != "Favoritas ✓" {
		t.Fatalf("listas da Marina: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("2"))
	if got := demo.LastSent(srv); got.Op != ipc.OpChatAction || got.Text != "list:7:1" {
		t.Fatalf("pedido: %+v", got)
	}
}

func TestComunidade(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	if !strings.Contains(ansi.Strip(m.View().Content), "Letras › Clube do livro") {
		t.Error("a lista não mostra a comunidade")
	}
	runCmd(m, m.open(m.chatFor("120000000000000003@g.us", "Clube")))
	runCmd(m, m.openProfile())
	if !strings.Contains(ansi.Strip(m.View().Content), "comunidade Letras") {
		t.Error("o perfil não mostra a comunidade")
	}
	runCmd(m, m.keyProfile("alt+o"))
	if m.popup == nil || len(m.popup.opts) != 3 || m.popup.opts[0].label != "📢 Avisos (você não participa)" {
		t.Fatalf("grupos da comunidade: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("3"))
	if m.active != "120000000000000003@g.us" || !strings.Contains(m.flash, "Poesia") {
		t.Errorf("grupo de que não participa: ativo %q, aviso %q", m.active, m.flash)
	}
}

func TestJuntarComunidades(t *testing.T) {
	list := []ipc.Chat{
		{JID: "a", CommunityJID: "c1"}, {JID: "x"}, {JID: "b", CommunityJID: "c1", CommunityAnnounce: true},
		{JID: "p", CommunityJID: "c1", Pinned: true}, {JID: "y"},
	}
	var got []string
	for _, c := range groupCommunities(list) {
		got = append(got, c.JID)
	}
	if strings.Join(got, ",") != "b,a,x,p,y" {
		t.Errorf("ordem: %v", got)
	}
}

func TestResponderEvento(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 70})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.open(m.chatFor("120000000000000001@g.us", "Trilha")))
	idx := slices.IndexFunc(m.msgs, func(x ipc.Message) bool { return x.ID == "t5" })
	if idx < 0 {
		t.Fatal("evento não carregou")
	}
	if s := ansi.Strip(m.View().Content); !strings.Contains(s, "2 vão · 1 talvez") || !strings.Contains(s, "ctrl+o responde") {
		t.Error("o cartão não mostra as respostas")
	}
	runCmd(m, m.openMedia(idx))
	if m.popup == nil || m.popup.opts[0].label != "Vou (2)" {
		t.Fatalf("ctrl+o: %+v", m.popup)
	}
	runCmd(m, m.keyPopup("2"))
	if got := demo.LastSent(srv); got.Op != ipc.OpEventRSVP || got.Msg != "t5" || got.Text != "maybe" {
		t.Fatalf("pedido: %+v", got)
	}
}

func TestStatus(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModAlt}))
	if m.stories == nil || len(m.stories.groups) != 5 || m.stories.groups[1].name != "Marina Alves" || m.stories.sel != 1 {
		t.Fatalf("status: %+v", m.stories)
	}
	screen := ansi.Strip(m.View().Content)
	for _, want := range []string{"Status", "Marina Alves", "2 novos", "Meu status", "Recentes", "Vistos", "Diego Rocha", "Silenciados", "Status ●2"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q", want)
		}
	}
	// enter abre o primeiro não visto; → passa ao seguinte.
	runCmd(m, m.keyStatus("enter"))
	if !strings.Contains(ansi.Strip(m.View().Content), "Exposição nova no museu!") {
		t.Error("não mostrou o status de texto")
	}
	runCmd(m, m.keyStatus("right"))
	if m.stories.idx != 1 || m.stories.groups[1].unseen != 0 {
		t.Fatalf("depois de ver os dois: idx %d, não vistos %d", m.stories.idx, m.stories.groups[1].unseen)
	}
	// r responde no privado, citando o status.
	runCmd(m, m.keyStatus("r"))
	if m.form == nil || m.form.title != "Responder a Marina" {
		t.Fatalf("r: %+v", m.form)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Responder a Marina") {
		t.Error("o formulário não aparece sobre o status")
	}
	for _, r := range "que lindo!" { // pelo caminho real das teclas
		runCmd(m, m.onKey(tea.KeyPressMsg{Code: r, Text: string(r)}))
	}
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if got := demo.LastSent(srv); got.Op != ipc.OpSend || got.Chat != "5511900000001@s.whatsapp.net" || got.ReplyTo != "status@broadcast|st3" {
		t.Fatalf("resposta: %+v", got)
	}
	// esc volta à lista; n publica um status.
	runCmd(m, m.keyStatus("esc"))
	runCmd(m, m.keyStatus("n"))
	m.form.fields[0].in.SetValue("no terminal")
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEnter}))
	// Antes de publicar, mostra quem vai ver; o padrão é cancelar.
	if m.popup == nil || m.popup.sel != 1 || !strings.Contains(m.popup.title, "todos os seus contatos (4 pessoas)") {
		t.Fatalf("confirmação: %+v", m.popup)
	}
	if got := demo.LastSent(srv); got.Op == ipc.OpPostStatus {
		t.Fatal("publicou sem confirmar")
	}
	runCmd(m, m.keyPopup("1"))
	if got := demo.LastSent(srv); got.Op != ipc.OpPostStatus || got.Text != "no terminal" {
		t.Fatalf("publicar: %+v", got)
	}
}

func TestExplorarCanais(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	key := func(k tea.KeyPressMsg) { runCmd(m, m.onKey(k)) }
	key(tea.KeyPressMsg{Code: 'y', Mod: tea.ModAlt}) // Eu → Explorar canais
	idx := slices.IndexFunc(m.meItems(), func(it meItem) bool { return it.label == "Explorar canais" })
	m.meSel = idx
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.chans == nil || len(m.chans.shown) != 2 {
		t.Fatalf("diretório: %+v", m.chans)
	}
	for _, r := range "receita" {
		key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	screen := ansi.Strip(m.View().Content)
	if len(m.chans.shown) != 1 || !strings.Contains(screen, "Receitas da Vó") || !strings.Contains(screen, "85,0 mil seguidores") {
		t.Fatalf("filtro: %+v", m.chans.shown)
	}
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.popup == nil || m.popup.title != "Receitas da Vó" {
		t.Fatalf("enter: %+v", m.popup)
	}
	key(tea.KeyPressMsg{Code: '1', Text: "1"}) // Seguir
	if got := demo.LastSent(srv); got.Op != ipc.OpFollow || got.Chat != "2@newsletter" {
		t.Fatalf("seguir: %+v", got)
	}
	if m.chans != nil || m.active != "2@newsletter" {
		t.Fatalf("depois de seguir: canais %v, ativo %q", m.chans != nil, m.active)
	}
}

func TestTranscrever(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.Serve(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 70})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	const trilha = "120000000000000001@g.us"
	runCmd(m, m.open(m.chatFor(trilha, "Trilha")))
	m.msgSel = slices.IndexFunc(m.msgs, func(x ipc.Message) bool { return x.ID == "t4" })
	runCmd(m, m.openMsgMenu())
	i := slices.IndexFunc(m.popup.opts, func(o popOpt) bool { return o.label == "Transcrever" })
	if i < 0 {
		t.Fatal("faltou Transcrever no menu do áudio")
	}
	runCmd(m, m.keyPopup(fmt.Sprint(i+1)))
	m.Update(m.loadMessages(trilha, 0)())
	if !strings.Contains(ansi.Strip(m.View().Content), "levem lanterna") {
		t.Error("a transcrição não aparece embaixo do áudio")
	}
}

func TestLoginPelaTUI(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "demo.sock")
	srv, err := demo.ServeLogin(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	m.Update(m.loadChats()())
	comContaDemo(t, m)
	m.Update(m.loadStatus()()) // o status do daemon sem sessão

	if m.status != "pairing" || m.pair == nil || m.pair.QR == "" {
		t.Fatalf("status %q, pair %+v", m.status, m.pair)
	}
	screen := ansi.Strip(m.View().Content)
	if os.Getenv("ZAPTERM_SHOW") != "" {
		t.Log("\n" + screen)
	}
	for _, want := range []string{"entrar no WhatsApp", "Aparelhos conectados → Conectar um aparelho",
		"tab: entrar com número de telefone", "▀"} {
		if !strings.Contains(screen, want) {
			t.Errorf("faltou %q na tela de login", want)
		}
	}
	if strings.Contains(screen, "Pesquisar conversa") {
		t.Error("a lista de conversas apareceu por baixo do login")
	}

	// Janela pequena para o QR: avisa em vez de cortar.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	if s := ansi.Strip(m.View().Content); !strings.Contains(s, "aumente para pelo menos") {
		t.Errorf("sem aviso de janela pequena:\n%s", s)
	}
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})

	// tab abre o campo do número; enter pede o código.
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyTab}))
	if m.form == nil || m.form.fields[0].label != "Número" {
		t.Fatal("tab não abriu o campo do número")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Entrar com número de telefone") {
		t.Error("o formulário não aparece sobre o login")
	}
	m.form.fields[0].in.SetValue("+55 (84) 99999-0000")
	runCmd(m, m.keyForm(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if got := demo.LastSent(srv); got.Op != ipc.OpPairPhone || got.Text != "5584999990000" {
		t.Fatalf("pedido ao daemon: %+v", got)
	}
	screen = ansi.Strip(m.View().Content)
	if !strings.Contains(screen, "D E M O - 1 2 3 4") || !strings.Contains(screen, "Conectar com número de telefone") {
		t.Fatalf("o código não apareceu:\n%s", screen)
	}
	// esc volta ao QR.
	runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape}))
	if strings.Contains(ansi.Strip(m.View().Content), "D E M O") {
		t.Error("esc não voltou ao QR")
	}

	// Erro do daemon aparece na tela.
	m.Update(evMsg{cli: m.cli, f: ipc.Frame{Event: ipc.EvStatus,
		Data: []byte(`{"state":"pairing","pair":{"qr":"2@x","err":"Este computador foi desconectado pelo celular."}}`)}})
	if !strings.Contains(ansi.Strip(m.View().Content), "desconectado pelo celular") {
		t.Error("o erro do daemon não aparece")
	}

	// ctrl+c sai.
	if cmd := m.onKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd == nil {
		t.Error("ctrl+c devia sair")
	}

	// Pareou: a tela de login some e a lista volta.
	m.Update(evMsg{cli: m.cli, f: ipc.Frame{Event: ipc.EvStatus, Data: []byte(`{"state":"online","me":"5500000000000@s.whatsapp.net","name":"Eu"}`)}})
	if m.status != "online" || m.pair != nil {
		t.Fatalf("depois de parear: %q %+v", m.status, m.pair)
	}
	if s := ansi.Strip(m.View().Content); strings.Contains(s, "entrar no WhatsApp") || !strings.Contains(s, "Pesquisar conversa") {
		t.Error("a lista não voltou depois de parear")
	}
}
