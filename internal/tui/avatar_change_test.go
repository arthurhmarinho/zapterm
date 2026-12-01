package tui

import (
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// daemonAnota responde nada e guarda os pedidos, para conferir o que a TUI
// pediu.
type daemonAnota struct {
	mu   sync.Mutex
	reqs []ipc.Request
	resp map[string]any // op → resposta
	sock string
}

func (d *daemonAnota) ops() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, r := range d.reqs {
		out = append(out, r.Op)
	}
	return out
}

func (d *daemonAnota) limpar() {
	d.mu.Lock()
	d.reqs = nil
	d.mu.Unlock()
}

// modeloAnotado: TUI 120×36 com uma conversa individual e um grupo, ligada a
// um daemonAnota.
func modeloAnotado(t *testing.T) (*model, *daemonAnota) {
	t.Helper()
	d := &daemonAnota{resp: map[string]any{}}
	sock := filepath.Join(t.TempDir(), "n.sock")
	srv, err := ipc.Listen(sock, func(_ uint64, req ipc.Request) (any, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.reqs = append(d.reqs, req)
		return d.resp[req.Op], nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.sock = sock
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	m := newModel(cli)
	m.imgs.enabled = true
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(chatsMsg{chats: []ipc.Chat{
		{JID: "ana@s.whatsapp.net", Name: "Ana", Kind: "dm", LastTS: 2, LastStatus: -1},
		{JID: "g@g.us", Name: "Grupo", Kind: "group", IsGroup: true, LastTS: 1, LastStatus: -1},
	}})
	return m, d
}

// rodar executa o comando (e os que ele juntou) até o fim, devolvendo as
// mensagens ao Update; os que esperam (tiques, eventos) ficam para trás.
func rodar(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		rodarMsg(m, msg)
	case <-time.After(300 * time.Millisecond):
	}
}

func rodarMsg(m *model, msg tea.Msg) {
	if b, ok := msg.(tea.BatchMsg); ok {
		for _, c := range b {
			rodar(m, c)
		}
		return
	}
	if msg == nil {
		return
	}
	// tea.Sequence é um slice de comandos de tipo não exportado.
	if cmds, ok := sequencia(msg); ok {
		for _, c := range cmds {
			rodar(m, c)
		}
		return
	}
	_, cmd := m.Update(msg)
	rodar(m, cmd)
}

func evento(m *model, name string, data any) tea.Cmd {
	raw, _ := json.Marshal(data)
	_, cmd := m.Update(evMsg{m.cli, ipc.Frame{Event: name, Data: raw}})
	return cmd
}

func pedidosDeFoto(d *daemonAnota, jid string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, r := range d.reqs {
		if r.Op == ipc.OpAvatar && r.Chat == jid {
			n++
		}
	}
	return n
}

func TestFotoTrocadaEPedidaDeNovo(t *testing.T) {
	m, d := modeloAnotado(t)
	const ana = "ana@s.whatsapp.net"
	foto := &ipc.Media{Preview: "/tmp/ana_1.png", Width: 96, Height: 96}
	m.avAsked[ana], m.avTries[ana] = time.Now(), 4
	m.avatars[ana] = foto
	d.limpar()

	cmd := evento(m, ipc.EvAvatar, ipc.AvatarChange{JIDs: []string{ana, "9@lid"}})
	if m.avatars[ana] != foto {
		t.Fatal("a imagem antiga sumiu antes de a nova chegar")
	}
	if len(m.avTries) != 0 {
		t.Fatalf("as falhas não zeraram: %v", m.avTries)
	}
	rodar(m, cmd)
	if pedidosDeFoto(d, ana) != 1 {
		t.Fatalf("pedidos: %v", d.ops())
	}
	// Removida: a resposta vazia volta às iniciais.
	m.Update(avatarMsg{jid: ana, media: nil})
	if m.avatars[ana] != nil {
		t.Fatal("a foto removida continua")
	}
	// Quem não está na tela só é liberado; o pedido sai quando aparecer.
	m.avAsked["longe@s.whatsapp.net"] = time.Now()
	evento(m, ipc.EvAvatar, ipc.AvatarChange{JIDs: []string{"longe@s.whatsapp.net"}})
	if _, ok := m.avAsked["longe@s.whatsapp.net"]; ok {
		t.Fatal("não liberou")
	}
}

// Na conversa de grupo, a foto removida do participante redesenha.
func TestRemocaoRedesenhaOGrupo(t *testing.T) {
	m, _ := modeloAnotado(t)
	c, _ := m.chatByJID("g@g.us")
	m.open(c)
	m.Update(msgsMsg{chat: "g@g.us", msgs: []ipc.Message{{ID: "1", Chat: "g@g.us", Sender: "bia@s.whatsapp.net",
		SenderName: "Bia", TS: 1, Kind: "text", Text: "oi"}}})
	m.avatars["bia@s.whatsapp.net"] = &ipc.Media{Preview: "/tmp/bia.png", Width: 96, Height: 96}
	m.rerenderKeepingPlace()
	antes := m.vp.View()
	m.Update(avatarMsg{jid: "bia@s.whatsapp.net", media: nil})
	if m.vp.View() == antes {
		t.Fatal("a conversa continuou com a foto removida")
	}
}

func TestReconexaoEFocoLiberamAsFotos(t *testing.T) {
	m, d := modeloAnotado(t)
	const ana = "ana@s.whatsapp.net"
	// Foco: só as pedidas há mais de 30 min.
	m.avAsked[ana] = time.Now().Add(-31 * time.Minute)
	m.avAsked["g@g.us"] = time.Now().Add(-29 * time.Minute)
	d.limpar()
	_, cmd := m.Update(tea.FocusMsg{})
	rodar(m, cmd)
	if pedidosDeFoto(d, ana) != 1 || pedidosDeFoto(d, "g@g.us") != 0 {
		t.Fatalf("foco: %v", d.ops())
	}
	// Reconexão: todas, e recarrega o resto que está na tela.
	c, _ := m.chatByJID(ana)
	m.open(c)
	m.stories = &stories{}
	m.profileOpen, m.gap = true, true
	d.limpar()
	novo, err := ipc.Dial(d.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer novo.Close()
	_, cmd = m.Update(reconnectMsg{cli: novo})
	if m.gap {
		t.Fatal("recarregou do fim com o buraco marcado")
	}
	rodar(m, cmd)
	ops := d.ops()
	for _, op := range []string{ipc.OpChats, ipc.OpStatus, ipc.OpMessages, ipc.OpStatuses, ipc.OpPins, ipc.OpProfile} {
		if !slices.Contains(ops, op) {
			t.Errorf("a reconexão não pediu %s: %v", op, ops)
		}
	}
	if pedidosDeFoto(d, ana) != 1 || pedidosDeFoto(d, "g@g.us") != 1 {
		t.Fatalf("reconexão: %v", ops)
	}
}

func TestFotoTrocadaRecarregaPerfilEEu(t *testing.T) {
	m, d := modeloAnotado(t)
	c, _ := m.chatByJID("ana@s.whatsapp.net")
	m.open(c)
	m.me = "eu@s.whatsapp.net"
	m.profileOpen = true
	d.limpar()
	rodar(m, evento(m, ipc.EvAvatar, ipc.AvatarChange{JIDs: []string{"outra@s.whatsapp.net"}}))
	if slices.Contains(d.ops(), ipc.OpProfile) {
		t.Fatal("recarregou por causa de outra pessoa")
	}
	rodar(m, evento(m, ipc.EvAvatar, ipc.AvatarChange{JIDs: []string{"ana@s.whatsapp.net"}}))
	if !slices.Contains(d.ops(), ipc.OpProfile) {
		t.Fatalf("perfil aberto não recarregou: %v", d.ops())
	}
	m.profileOpen, m.meOpen, m.meData = false, true, &ipc.Me{JID: "eu@s.whatsapp.net"}
	rodar(m, evento(m, ipc.EvAvatar, ipc.AvatarChange{JIDs: []string{"eu@s.whatsapp.net"}}))
	if !slices.Contains(d.ops(), ipc.OpMe) {
		t.Fatalf("tela Eu aberta não recarregou: %v", d.ops())
	}
}

// O daemon some com a TUI parada (fila cheia): ela percebe e reconecta.
func TestConexaoFechadaReconecta(t *testing.T) {
	m, _ := modeloAnotado(t)
	m.cli.Close()
	var msg tea.Msg
	for msg = waitEvent(m.cli)(); ; msg = waitEvent(m.cli)() {
		if _, ok := msg.(goneMsg); ok {
			break
		}
	}
	if _, cmd := m.Update(msg); cmd == nil || m.status == "online" {
		t.Fatal("não agendou a reconexão")
	}
}

// sequencia abre o tea.Sequence, que é um []tea.Cmd de tipo não exportado.
func sequencia(msg tea.Msg) ([]tea.Cmd, bool) {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeFor[tea.Cmd]() {
		return nil, false
	}
	var out []tea.Cmd
	for i := range v.Len() {
		out = append(out, v.Index(i).Interface().(tea.Cmd))
	}
	return out, true
}
