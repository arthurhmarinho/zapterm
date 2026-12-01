package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/demo"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

func digitar(m *model, s string) {
	for _, r := range s {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)}) // os comandos (piscar, gravar) ficam de fora
	}
}

func TestBuscaMostraContatosSemConversa(t *testing.T) {
	for _, dim := range [][2]int{{70, 16}, {120, 30}} {
		m, _ := modeloDemo(t, dim[0], dim[1], false)
		m.input.Reset()
		runCmd(m, m.onKey(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}))
		_, cmd := m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"}) // a 1ª letra pede a agenda
		runCmd(m, cmd)
		digitar(m, "ar")
		i := slices.IndexFunc(m.list, func(c ipc.Chat) bool { return c.Name == "Mário Encanador" })
		j := slices.IndexFunc(m.list, func(c ipc.Chat) bool { return c.Name == "Marina Alves" })
		if i < 0 || j < 0 || j > i {
			t.Fatalf("lista: %+v", m.list)
		}
		for range m.list {
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		m.cursor = i
		m.scrollList()
		s := tela(m)
		if !strings.Contains(s, "Contatos") || !strings.Contains(s, "Mário Encanador") || !strings.Contains(s, "+5511900000022") {
			t.Fatalf("seção:\n%s", s)
		}
		for n, l := range strings.Split(m.View().Content, "\n") {
			if w := ansi.StringWidth(l); w > dim[0] {
				t.Fatalf("linha %d com %d colunas", n, w)
			}
		}
		// Enter abre a conversa, ainda vazia.
		runCmd(m, m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}))
		if m.active != "5511900000022@s.whatsapp.net" || m.activeChat.Name != "Mário Encanador" {
			t.Fatalf("abriu %q", m.active)
		}
		if s := tela(m); !strings.Contains(s, "Nenhuma mensagem ainda") {
			t.Fatalf("conversa vazia:\n%s", s)
		}
	}
	// Quem já tem conversa na lista não repete, mesmo que a agenda o traga.
	m, _ := modeloDemo(t, 120, 30, false)
	m.contacts = []ipc.Chat{{JID: m.chats[0].JID, Name: m.chats[0].Name, Kind: "dm"}}
	m.startSearch()
	m.search.SetValue("marina")
	m.applyFilter()
	if len(m.list) != 1 {
		t.Fatalf("repetiu: %+v", m.list)
	}
}

func TestTrocarFotoPelaTelaEu(t *testing.T) {
	m, d := modeloAnotado(t)
	m.Update(meMsg{&ipc.Me{JID: "eu@s.whatsapp.net", Photo: &ipc.Media{Preview: "/x.png", Width: 1, Height: 1}}, true})
	i := slices.IndexFunc(m.meItems(), func(it meItem) bool { return it.label == "Foto" })
	if i < 0 {
		t.Fatal("sem o item Foto")
	}
	fotos := func() (out []string) {
		for _, r := range d.reqs {
			if r.Op == ipc.OpSetMe {
				out = append(out, r.Text+"="+r.Options[0])
			}
		}
		return
	}
	// Trocar: pergunta antes, com Cancelar marcado.
	m.Update(mePhotoMsg{"/tmp/eu.png"})
	if m.popup == nil || m.popup.sel != 1 || !strings.Contains(m.popup.title, "eu.png") {
		t.Fatalf("%+v", m.popup)
	}
	rodar(m, m.keyPopup("enter"))
	if len(fotos()) != 0 {
		t.Fatalf("trocou no cancelar: %v", fotos())
	}
	m.Update(mePhotoMsg{"/tmp/eu.png"})
	rodar(m, m.keyPopup("1"))
	// Tirar.
	m.Update(meMsg{&ipc.Me{JID: "eu@s.whatsapp.net", Photo: &ipc.Media{Preview: "/x.png", Width: 1, Height: 1}}, true})
	m.meSel = i
	rodar(m, m.activateMe())
	rodar(m, m.keyPopup("2"))
	if m.popup == nil || !strings.Contains(m.popup.title, "Tirar a sua foto") || m.popup.sel != 1 {
		t.Fatalf("%+v", m.popup)
	}
	rodar(m, m.keyPopup("1"))
	if got := strings.Join(fotos(), " "); got != "photo=/tmp/eu.png photo=" {
		t.Fatalf("%q", got)
	}
	// Seletor que volta depois de fechar a tela: nada.
	m.closeMe()
	m.popup = nil
	m.Update(mePhotoMsg{"/tmp/eu.png"})
	if m.popup != nil {
		t.Fatal("perguntou fora da tela Eu")
	}
}

func TestGrupoSoDeAdminsBloqueiaACaixa(t *testing.T) {
	m, d := abrirGrupo(t, ipc.Message{ID: "1", Chat: "g@g.us", Sender: "bia", SenderName: "Bia", TS: 1000, Kind: "text", Text: "oi"})
	digitar(m, "rascunho")
	d.limpar()
	m.Update(groupStateMsg{"g@g.us", ipc.GroupState{Announce: true}})
	s := tela(m)
	if !strings.Contains(s, "Só admins mandam mensagens neste grupo") || strings.Contains(s, "rascunho") || m.View().Cursor != nil {
		t.Fatalf("caixa:\n%s", s)
	}
	digitar(m, "x")
	m.Update(tea.PasteMsg{Content: "colado"})
	m.Update(pasteTextMsg("colado"))
	for _, k := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: 'r', Mod: tea.ModCtrl}, {Code: 's', Mod: tea.ModCtrl},
		{Code: 't', Mod: tea.ModCtrl}, {Code: 'f', Mod: tea.ModAlt}, {Code: 'v', Mod: tea.ModCtrl}, {Code: '/', Text: "/"}} {
		_, cmd := m.Update(k)
		rodar(m, cmd)
	}
	g := m.geom()
	m.Update(tea.MouseClickMsg{X: g.stickerBtnX, Y: g.inputY + 1, Button: tea.MouseLeft})
	m.Update(tea.MouseClickMsg{X: g.clipBtnX, Y: g.inputY + 1, Button: tea.MouseLeft})
	if m.input.Value() != "rascunho" || m.picking || m.rec != nil || m.replyTo != nil || m.popup != nil || m.slash.open {
		t.Fatalf("escreveu: %q", m.input.Value())
	}
	for _, op := range d.ops() {
		if strings.HasPrefix(op, "send") || op == ipc.OpStickers || op == ipc.OpTyping {
			t.Fatalf("pediu %s", op)
		}
	}
	// Reagir continua valendo.
	m.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if !m.reacting {
		t.Fatal("reagir foi bloqueado")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	// Com o foco na lista, enter abre a conversa escolhida.
	m.focus, m.cursor = paneList, 0
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.active != "ana@s.whatsapp.net" {
		t.Fatalf("enter na lista: %q", m.active)
	}
	// Virou admin: GroupInfo avisa, o estado volta e a caixa abre.
	c, _ := m.chatByJID("g@g.us")
	m.open(c)
	d.resp[ipc.OpGroupState] = ipc.GroupState{Announce: true, Admin: true}
	rodar(m, evento(m, ipc.EvGroup, "g@g.us"))
	if m.cantWrite() != "" || !strings.Contains(tela(m), "rascunho") {
		t.Fatalf("continua bloqueado:\n%s", tela(m))
	}
}

// ---------- rascunhos ----------

func contaDeTeste(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	f, err := paths.Drafts("5511")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func comConta(m *model) { m.Update(statusMsg{State: "online", Me: "5511@s.whatsapp.net", Name: "Eu"}) }

func TestRascunhoSobreviveAoFechar(t *testing.T) {
	f := contaDeTeste(t)
	m, _ := modeloAnotado(t)
	comConta(m)
	ana, _ := m.chatByJID("ana@s.whatsapp.net")
	grupo, _ := m.chatByJID("g@g.us")
	m.open(ana)
	digitar(m, "oi ana")
	if !m.draftTick {
		t.Fatal("digitar não marcou a gravação")
	}
	m.Update(draftSaveMsg{})
	st, err := os.Stat(f)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("arquivo: %v", err)
	}
	m.open(grupo)
	digitar(m, "oi grupo")
	m.persistDrafts() // ao sair

	m2, d2 := modeloAnotado(t)
	comConta(m2)
	if m2.draftText(ana.JID) != "oi ana" || !strings.Contains(tela(m2), "Rascunho: oi grupo") {
		t.Fatalf("não voltou: %+v\n%s", m2.drafts, tela(m2))
	}
	rodar(m2, m2.open(ana))
	if m2.input.Value() != "oi ana" {
		t.Fatalf("caixa: %q", m2.input.Value())
	}
	// Enviar apaga do arquivo na hora.
	_, cmd := m2.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := readDrafts("5511"); got[ana.JID] != "" {
		t.Fatalf("enviado e ainda no arquivo: %v", got)
	}
	rodar(m2, cmd)
	if !slices.Contains(d2.ops(), ipc.OpSend) {
		t.Fatal("não enviou")
	}
	if got := readDrafts("5511"); got[ana.JID] != "" || got[grupo.JID] != "oi grupo" {
		t.Fatalf("depois de enviar: %v", got)
	}
	// Outra conta não vê.
	m3, _ := modeloAnotado(t)
	m3.Update(statusMsg{State: "online", Me: "5599@s.whatsapp.net"})
	if len(m3.drafts) != 0 {
		t.Fatalf("rascunho de outra conta: %+v", m3.drafts)
	}
}

// Duas TUIs abertas: cada uma grava o seu, sem apagar o da outra.
func TestRascunhosDeDuasJanelas(t *testing.T) {
	contaDeTeste(t)
	a, _ := modeloAnotado(t)
	b, _ := modeloAnotado(t)
	comConta(a)
	comConta(b)
	ca, _ := a.chatByJID("ana@s.whatsapp.net")
	cb, _ := b.chatByJID("g@g.us")
	a.open(ca)
	b.open(cb)
	digitar(a, "da A")
	a.persistDrafts()
	digitar(b, "da B")
	b.persistDrafts()
	if got := readDrafts("5511"); got[ca.JID] != "da A" || got[cb.JID] != "da B" {
		t.Fatalf("%v", got)
	}
	// Apagar o texto numa tira só o dela; sem nenhum, o arquivo some.
	a.input.Reset()
	a.persistDrafts()
	if got := readDrafts("5511"); len(got) != 1 || got[cb.JID] != "da B" {
		t.Fatalf("%v", got)
	}
	b.input.Reset()
	b.persistDrafts()
	f, _ := paths.Drafts("5511")
	if _, err := os.Stat(f); err == nil {
		t.Fatal("arquivo vazio ficou")
	}
	if es, _ := os.ReadDir(filepath.Dir(f)); len(es) != 0 {
		t.Fatalf("sobrou: %v", es)
	}
}

func TestRascunhoNaoEEdicaoNemSobrevivAoLogout(t *testing.T) {
	f := contaDeTeste(t)
	m, _ := modeloAnotado(t)
	comConta(m)
	ana, _ := m.chatByJID("ana@s.whatsapp.net")
	m.open(ana)
	// Editando uma mensagem, a caixa não é rascunho.
	m.editing = &ipc.Message{ID: "1", Chat: ana.JID}
	m.input.SetValue("texto da mensagem editada")
	m.persistDrafts()
	if _, err := os.Stat(f); err == nil {
		t.Fatal("a edição virou rascunho")
	}
	m.editing = nil
	m.input.SetValue("segredo")
	m.persistDrafts()
	if _, err := os.Stat(f); err != nil {
		t.Fatal("não gravou")
	}
	m.Update(statusMsg{State: "logged_out", Me: "5511@s.whatsapp.net"})
	if _, err := os.Stat(f); err == nil || m.input.Value() != "" || len(m.drafts) != 0 {
		t.Fatalf("depois de desconectar: %v %q", err, m.input.Value())
	}
	m.persistDrafts() // o fim do programa não pode trazer de volta
	if _, err := os.Stat(f); err == nil {
		t.Fatal("o rascunho voltou ao sair")
	}
	// Arquivo estragado não quebra.
	os.WriteFile(f, []byte("{lixo"), 0o600)
	m2, _ := modeloAnotado(t)
	comConta(m2)
	if len(m2.drafts) != 0 {
		t.Fatalf("%+v", m2.drafts)
	}
}

func TestDemoTemGrupoDeAdmins(t *testing.T) {
	m, srv := modeloDemo(t, 120, 30, false)
	c, _ := m.chatByJID("120000000000000005@g.us")
	runCmd(m, m.open(c))
	if m.cantWrite() == "" {
		t.Fatal("o grupo de demonstração devia ser só de admins")
	}
	_ = demo.LastSent(srv)
}
