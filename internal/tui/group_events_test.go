package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func abrirGrupo(t *testing.T, msgs ...ipc.Message) (*model, *daemonAnota) {
	t.Helper()
	m, d := modeloAnotado(t)
	m.imgs.enabled = false
	c, _ := m.chatByJID("g@g.us")
	rodar(m, m.open(c))
	m.Update(msgsMsg{chat: "g@g.us", msgs: msgs})
	d.limpar()
	return m, d
}

func TestLinhaDeSistemaNaConversa(t *testing.T) {
	m, d := abrirGrupo(t,
		ipc.Message{ID: "1", Chat: "g@g.us", Sender: "bia", SenderName: "Bia", TS: 1000, Kind: "text", Text: "oi"},
		ipc.Message{ID: "sys-1", Chat: "g@g.us", TS: 2000, Kind: ipc.KindSystem, Text: "Ana removeu Caio"},
		ipc.Message{ID: "2", Chat: "g@g.us", Sender: "bia", SenderName: "Bia", TS: 3000, Kind: ipc.KindWaiting, Text: "Aguardando esta mensagem."})
	s := tela(m)
	for _, l := range strings.Split(s, "\n") {
		if i := strings.Index(l, "Ana removeu Caio"); i >= 0 && strings.Contains(l[i:], "╮") {
			t.Fatal("a linha de sistema virou balão")
		}
	}
	if !strings.Contains(s, "Ana removeu Caio") || !strings.Contains(s, "⏳ Aguardando") {
		t.Fatalf("faltou:\n%s", s)
	}
	// Nenhuma ação age sobre ela.
	m.setSel(1)
	for _, k := range []tea.KeyPressMsg{{Code: 'r', Mod: tea.ModCtrl}, {Code: 'e', Mod: tea.ModCtrl}, {Code: 'd', Mod: tea.ModAlt},
		{Code: 's', Mod: tea.ModAlt}, {Code: 'w', Mod: tea.ModAlt}, {Code: '.', Mod: tea.ModAlt}, {Code: 'o', Mod: tea.ModCtrl}} {
		_, cmd := m.Update(k)
		rodar(m, cmd)
		ops := slices.DeleteFunc(d.ops(), func(op string) bool { return op == ipc.OpViewing })
		if m.replyTo != nil || m.reacting || m.popup != nil || m.forwarding != nil || len(ops) != 0 {
			t.Fatalf("%s agiu sobre a linha de sistema (%v)", k.String(), d.ops())
		}
	}
	// Numa seleção de várias, fica de fora.
	m.msgSel, m.selAnchor = 1, 0
	if got := m.selectedMsgs(); len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("seleção: %+v", got)
	}
}

// O divisor de não lidas não conta as linhas de sistema.
func TestDivisorPulaLinhaDeSistema(t *testing.T) {
	m, _ := modeloAnotado(t)
	c, _ := m.chatByJID("g@g.us")
	c.Unread = 1
	m.open(c)
	m.Update(msgsMsg{chat: "g@g.us", msgs: []ipc.Message{
		{ID: "1", Chat: "g@g.us", Sender: "bia", TS: 1000, Kind: "text", Text: "lida"},
		{ID: "2", Chat: "g@g.us", Sender: "bia", TS: 2000, Kind: "text", Text: "nova"},
		{ID: "sys", Chat: "g@g.us", TS: 3000, Kind: ipc.KindSystem, Text: "Ana saiu"}}})
	if m.unreadID != "2" {
		t.Fatalf("divisor em %q", m.unreadID)
	}
}

func TestNomesTrocamNaConversa(t *testing.T) {
	m, _ := abrirGrupo(t, ipc.Message{ID: "1", Chat: "g@g.us", Sender: "bia@s.whatsapp.net", SenderName: "+5511", TS: 1000, Kind: "text", Text: "oi"},
		ipc.Message{ID: "2", Chat: "g@g.us", Sender: "eu", SenderName: "você", FromMe: true, TS: 2000, Kind: "text", Text: "olá",
			Quote: &ipc.Quote{ID: "1", Sender: "bia@s.whatsapp.net", SenderName: "+5511", Text: "oi"}})
	m.members["g@g.us"] = []ipc.Member{{Name: "+5511"}}
	m.statuses = []ipc.Message{stMsg("s", "bia@s.whatsapp.net", 1, false)}
	rodar(m, evento(m, ipc.EvNames, map[string]string{"bia@s.whatsapp.net": "Bia Nova", "eu": "Errado"}))
	if m.msgs[0].SenderName != "Bia Nova" || m.msgs[1].Quote.SenderName != "Bia Nova" || m.msgs[1].SenderName != "você" ||
		m.statuses[0].SenderName != "Bia Nova" || len(m.members) != 0 {
		t.Fatalf("%+v %+v", m.msgs, m.members)
	}
	if strings.Count(tela(m), "Bia Nova") != 2 {
		t.Fatalf("a conversa não redesenhou:\n%s", tela(m))
	}
}

func TestEvGrupoEsqueceParticipantesEAdmin(t *testing.T) {
	m, d := abrirGrupo(t)
	m.members["g@g.us"] = []ipc.Member{{Name: "velho"}}
	m.admins = map[string]bool{"g@g.us": true, "outro@g.us": true}
	m.profileOpen = true
	d.resp[ipc.OpAmAdmin] = false
	rodar(m, evento(m, ipc.EvGroup, "g@g.us"))
	evento(m, ipc.EvGroup, "outro@g.us")
	if _, ok := m.members["g@g.us"]; ok || m.admins["g@g.us"] || m.admins["outro@g.us"] {
		t.Fatalf("%v %v", m.members, m.admins)
	}
	if !slices.Contains(d.ops(), ipc.OpProfile) || !slices.Contains(d.ops(), ipc.OpAmAdmin) {
		t.Fatalf("%v", d.ops())
	}
}

func TestAvisoDaContaNoRodape(t *testing.T) {
	m, d := modeloAnotado(t)
	m.Update(statusMsg{State: "offline", Note: "O WhatsApp bloqueou este número"})
	linhas := strings.Split(tela(m), "\n")
	if !strings.Contains(linhas[len(linhas)-1], "⚠ O WhatsApp bloqueou este número") {
		t.Fatalf("rodapé: %q", linhas[len(linhas)-1])
	}
	m.Update(statusMsg{State: "online"})
	if strings.Contains(tela(m), "⚠") {
		t.Fatal("o aviso ficou depois de reconectar")
	}
	m.meOpen, m.meData = true, &ipc.Me{}
	d.limpar()
	rodar(m, evento(m, ipc.EvMe, nil))
	if !slices.Contains(d.ops(), ipc.OpMe) {
		t.Fatal("privacidade trocada no celular não recarregou a tela Eu")
	}
}

// O convite que veio numa mensagem usa o mesmo fluxo do link.
func TestConviteNaMensagemAbreOGrupo(t *testing.T) {
	m, d := abrirGrupo(t, ipc.Message{ID: "1", Chat: "g@g.us", Sender: "bia", SenderName: "Bia", TS: 1000, Kind: "other", HasRaw: true,
		Text: "[convite de grupo: Trilha]", Card: &ipc.Card{Type: "invite", Title: "Trilha", URL: "invite:g@g.us|1"}})
	if !strings.Contains(ansi.Strip(m.View().Content), "ctrl+o mostra o grupo") {
		t.Fatal("cartão sem a dica")
	}
	d.resp[ipc.OpGroupByLink] = ipc.GroupPreview{Name: "Trilha", Members: 3, JID: "novo@g.us"}
	rodar(m, m.openMedia(0))
	if m.popup == nil || m.popup.opts[0].label != "Entrar no grupo" {
		t.Fatalf("%+v", m.popup)
	}
	rodar(m, m.popup.opts[0].run())
	i := slices.IndexFunc(d.reqs, func(r ipc.Request) bool { return r.Op == ipc.OpJoinLink })
	if i < 0 || d.reqs[i].Text != "invite:g@g.us|1" {
		t.Fatalf("%v", d.ops())
	}
}
