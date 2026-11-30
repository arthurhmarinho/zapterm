package tui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func stMsg(id, sender string, ts int64, seen bool) ipc.Message {
	m := ipc.Message{ID: id, Chat: statusChat, Sender: sender, SenderName: sender, TS: ts, Kind: "text", Text: "texto " + id}
	if seen {
		m.Status = 3
	}
	if sender == "eu" {
		m.FromMe, m.Sender = true, "eu@s.whatsapp.net"
	}
	return m
}

func TestStatusNaoEntraNaListaDaTUI(t *testing.T) {
	m, _ := modeloAnotado(t)
	n := len(m.chats)
	evento(m, ipc.EvChat, ipc.Chat{JID: statusChat, Name: "status", LastTS: 99})
	if len(m.chats) != n {
		t.Fatalf("EvChat entrou na lista: %+v", m.chats)
	}
	m.Update(chatsMsg{chats: append(slices.Clone(m.chats), ipc.Chat{JID: statusChat, LastTS: 99})})
	if len(m.chats) != n {
		t.Fatalf("entrou na lista: %+v", m.chats)
	}
	evento(m, ipc.EvOpen, ipc.Open{Chat: statusChat})
	m.open(ipc.Chat{JID: statusChat})
	if m.active == statusChat || m.pendingOpen.JID == statusChat {
		t.Fatal("abriu o status como conversa")
	}
}

func TestEvStatusesMantemPessoaEItem(t *testing.T) {
	m, d := modeloAnotado(t)
	m.stories = &stories{}
	lista := []ipc.Message{stMsg("a1", "ana", 1, false), stMsg("a2", "ana", 2, false), stMsg("b1", "bia", 3, false)}
	m.Update(statusesMsg(lista))
	s := m.stories
	s.sel = slices.IndexFunc(s.groups, func(g statusGroup) bool { return g.sender == "ana" })
	m.showStatus(1) // a2

	d.limpar()
	d.resp[ipc.OpStatuses] = lista
	rodar(m, evento(m, ipc.EvStatuses, nil))
	if !slices.Contains(d.ops(), ipc.OpStatuses) {
		t.Fatalf("não recarregou: %v", d.ops())
	}
	// Chegou o meu (entra na frente), a ana tem um mais antigo e foi vista.
	m.Update(statusesMsg{stMsg("a0", "ana", 0, true), stMsg("a1", "ana", 1, true), stMsg("a2", "ana", 2, true),
		stMsg("b1", "bia", 3, false), stMsg("m1", "eu", 4, false)})
	g := s.groups[s.sel]
	if g.sender != "ana" || g.items[s.idx].ID != "a2" || !s.open {
		t.Fatalf("perdeu o lugar: %s %d aberto=%v", g.sender, s.idx, s.open)
	}
	// O aberto foi apagado: fica o vizinho da mesma pessoa.
	m.Update(statusesMsg{stMsg("a0", "ana", 0, true), stMsg("a1", "ana", 1, true), stMsg("b1", "bia", 3, false)})
	if g := s.groups[s.sel]; g.sender != "ana" || g.items[s.idx].ID != "a1" || !s.open {
		t.Fatalf("depois de apagar: %s %s", g.sender, g.items[s.idx].ID)
	}
	// "Meu status" selecionado continua sendo o meu.
	m.Update(statusesMsg{stMsg("m1", "eu", 4, false), stMsg("b1", "bia", 5, false)})
	s.open = false
	s.sel = slices.IndexFunc(s.groups, func(g statusGroup) bool { return g.mine })
	m.Update(statusesMsg{stMsg("c1", "caio", 9, false), stMsg("b1", "bia", 5, false), stMsg("m1", "eu", 4, false)})
	if !s.groups[s.sel].mine {
		t.Fatal("saiu de Meu status")
	}
}

// A foto do status é transmitida no mesmo Update em que chega.
func TestFotoDoStatusSaiNoMesmoUpdate(t *testing.T) {
	m, _ := modeloAnotado(t)
	m.stories = &stories{}
	foto := filepath.Join(t.TempDir(), "s.png")
	f, _ := os.Create(foto)
	_ = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 40, 40)))
	f.Close()
	x := stMsg("a1", "ana", 1, false)
	x.Kind, x.Text, x.HasRaw = "image", "[imagem]", true
	m.Update(statusesMsg{x})
	m.stories.sel = slices.IndexFunc(m.stories.groups, func(g statusGroup) bool { return g.sender == "ana" })
	m.showStatus(0)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	_, cmd := m.Update(statusMediaMsg{id: "a1", md: &ipc.Media{Path: foto, Preview: foto, Width: 40, Height: 40}})
	if cmd == nil {
		t.Fatal("nada foi transmitido")
	}
	if !strings.Contains(m.View().Content, "\U0010eeee") {
		t.Fatal("o quadro não usa a imagem")
	}
}

// Clique e roda sobre status e canais não chegam à conversa escondida.
func TestMouseNaoVazaParaAConversa(t *testing.T) {
	for _, tela := range []string{"status", "canais"} {
		m, d := modeloAnotado(t)
		c, _ := m.chatByJID("ana@s.whatsapp.net")
		m.open(c)
		var msgs []ipc.Message
		for i := range pageSize {
			msgs = append(msgs, ipc.Message{ID: string(rune('a'+i%26)) + string(rune('0'+i/26)), Chat: c.JID, Sender: c.JID,
				TS: int64(i + 1), Kind: "text", Text: "linha\nlinha\nlinha"})
		}
		m.Update(msgsMsg{chat: c.JID, msgs: msgs})
		if tela == "status" {
			m.stories = &stories{}
			m.Update(statusesMsg{stMsg("a1", "ana", 1, false), stMsg("b1", "bia", 2, false)})
		} else {
			m.chans = &chanDir{shown: []ipc.Channel{{JID: "1@newsletter", Name: "Um"}, {JID: "2@newsletter", Name: "Dois"}}}
		}
		m.focus = paneList
		d.limpar()
		off, sel := m.vp.YOffset(), m.msgSel
		g := m.geom()
		var cmds []tea.Cmd
		for range 200 {
			cmds = append(cmds, m.onWheel(tea.MouseWheelMsg{X: g.chatX + 10, Y: 15, Button: tea.MouseWheelUp}))
		}
		for _, y := range []int{4, 15, g.inputY + 1} { // cabeçalho fica de fora: é a seta de voltar
			for _, x := range []int{g.chatX + 3, g.chatX + 40, g.stickerBtnX, g.clipBtnX} {
				cmds = append(cmds, m.onClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
			}
		}
		for _, cmd := range cmds {
			rodar(m, cmd)
		}
		if m.vp.YOffset() != off || m.msgSel != sel || m.focus == paneChat || m.picking || m.profileOpen || m.loadingOld {
			t.Errorf("%s: mexeu na conversa escondida", tela)
		}
		for _, op := range d.ops() {
			if op == ipc.OpMessages || op == ipc.OpProfile || op == ipc.OpStickers {
				t.Errorf("%s: pediu %s", tela, op)
			}
		}
	}
}
