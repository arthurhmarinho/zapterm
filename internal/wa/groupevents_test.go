package wa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

var (
	grupoJID = types.NewJID("120000000000000001", types.GroupServer)
	ana      = types.NewJID("5511900000001", types.DefaultUserServer)
	bia      = types.NewJID("5511900000002", types.DefaultUserServer)
	caio     = types.NewJID("5511900000003", types.DefaultUserServer)
	euJID    = types.NewJID("5511900000000", types.DefaultUserServer)
)

func daemonComGrupo(t *testing.T) (*Daemon, *ipc.Client) {
	t.Helper()
	d, _ := daemonQueAnota(t)
	for j, n := range map[types.JID]string{ana: "Ana", bia: "Bia", caio: "Caio"} {
		if err := d.cli.Store.Contacts.PutContactName(context.Background(), j, n, n); err != nil {
			t.Fatal(err)
		}
	}
	_ = d.st.UpsertChat(grupoJID.String(), "Trilha", true, 1000, 0)
	return d, ouvirEventos(t, d)
}

func linhas(t *testing.T, d *Daemon) []string {
	t.Helper()
	msgs, err := d.st.Messages(grupoJID.String(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		if m.Kind == ipc.KindSystem {
			out = append(out, m.Text)
		}
	}
	return out
}

func TestLinhasDoGrupo(t *testing.T) {
	casos := []struct {
		ev   events.GroupInfo
		want string
	}{
		{events.GroupInfo{Join: []types.JID{bia}, Sender: &ana}, "Ana adicionou Bia"},
		{events.GroupInfo{Join: []types.JID{bia, caio}, Sender: &ana}, "Ana adicionou Bia e Caio"},
		{events.GroupInfo{Join: []types.JID{euJID}, Sender: &ana}, "Ana adicionou você"},
		{events.GroupInfo{Join: []types.JID{bia}, JoinReason: "invite"}, "Bia entrou pelo link de convite"},
		{events.GroupInfo{Join: []types.JID{bia}}, "Bia entrou"},
		{events.GroupInfo{Leave: []types.JID{bia}, Sender: &bia}, "Bia saiu"},
		{events.GroupInfo{Leave: []types.JID{bia}, Sender: &ana}, "Ana removeu Bia"},
		{events.GroupInfo{Leave: []types.JID{bia}, Sender: &euJID}, "Você removeu Bia"},
		{events.GroupInfo{Promote: []types.JID{bia}, Sender: &ana}, "Ana tornou admin: Bia"},
		{events.GroupInfo{Promote: []types.JID{euJID}}, "Você agora é admin"},
		{events.GroupInfo{Demote: []types.JID{bia}, Sender: &ana}, "Ana tirou de admin: Bia"},
		{events.GroupInfo{Name: &types.GroupName{Name: "Pico"}, Sender: &ana}, "Ana mudou o nome do grupo para “Pico”"},
		{events.GroupInfo{Topic: &types.GroupTopic{Topic: "x"}, Sender: &ana}, "Ana mudou a descrição do grupo"},
		{events.GroupInfo{Topic: &types.GroupTopic{TopicDeleted: true}}, "A descrição do grupo foi apagada"},
		{events.GroupInfo{Announce: &types.GroupAnnounce{IsAnnounce: true}, Sender: &ana}, "Ana mudou o grupo: só admins mandam mensagens"},
		{events.GroupInfo{Announce: &types.GroupAnnounce{}}, "Todos mandam mensagens"},
	}
	for _, c := range casos {
		d, cli := daemonComGrupo(t)
		e := c.ev
		e.JID, e.Timestamp = grupoJID, time.UnixMilli(5000)
		d.onEvent(&e)
		d.onEvent(&e) // o mesmo aviso de novo (reconexão): não duplica
		if got := linhas(t, d); len(got) != 1 || got[0] != c.want {
			t.Errorf("%q, quer %q", got, c.want)
		}
		if f := esperarEvento(cli, ipc.EvMessage, time.Second); f == nil {
			t.Errorf("%s: a TUI não soube", c.want)
		}
		if ch, _ := d.st.Chat(grupoJID.String()); ch.Unread != 0 || ch.LastTS != 1000 || ch.LastText != "" {
			t.Errorf("%s: mexeu na conversa %+v", c.want, ch)
		}
		if len(d.notif.pending) != 0 {
			t.Errorf("%s: notificou", c.want)
		}
	}
	// A foto vem por outro evento.
	d, _ := daemonComGrupo(t)
	d.onEvent(&events.Picture{JID: grupoJID, Author: ana, Timestamp: time.UnixMilli(5000)})
	d.onEvent(&events.Picture{JID: grupoJID, Remove: true, Timestamp: time.UnixMilli(6000)})
	if got := strings.Join(linhas(t, d), "|"); got != "Ana mudou a foto do grupo|A foto do grupo foi removida" {
		t.Errorf("foto: %s", got)
	}
}

func TestMudancaNoGrupoEsqueceOsParticipantes(t *testing.T) {
	d, cli := daemonComGrupo(t)
	chat := grupoJID.String()
	membersMu.Lock()
	members[chat] = membersCache{at: time.Now(), list: []ipc.Member{{Name: "velho"}}}
	membersMu.Unlock()
	adminMu.Lock()
	adminCache[chat] = adminEntry{at: time.Now(), state: ipc.GroupState{Admin: true}}
	adminMu.Unlock()
	d.onEvent(&events.GroupInfo{JID: grupoJID, Timestamp: time.Now(), Demote: []types.JID{euJID}})
	membersMu.Lock()
	_, m := members[chat]
	membersMu.Unlock()
	adminMu.Lock()
	_, a := adminCache[chat]
	adminMu.Unlock()
	if m || a {
		t.Fatalf("cache: participantes %v admin %v", m, a)
	}
	if esperarEvento(cli, ipc.EvGroup, time.Second) == nil {
		t.Fatal("a TUI não soube")
	}
}

// Linha de sistema não é mensagem: não dá para agir sobre ela nem citá-la.
func TestLinhaDeSistemaNaoEMensagem(t *testing.T) {
	d, _ := daemonComGrupo(t)
	chat := grupoJID.String()
	d.systemLine(chat, time.Now(), "Ana saiu")
	msgs, _ := d.st.Messages(chat, 10, 0)
	id := msgs[0].ID
	for _, op := range []string{ipc.OpReact, ipc.OpRevoke, ipc.OpEdit, ipc.OpPin, ipc.OpKeep, ipc.OpStar, ipc.OpDeleteMe} {
		if _, err := d.handle(1, ipc.Request{Op: op, Chat: chat, Msg: id, Text: "1"}); !errors.Is(err, errOwnLine) {
			t.Errorf("%s: %v", op, err)
		}
	}
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpForward, Chat: anaJID, SrcChat: chat, Msg: id}); !errors.Is(err, errOwnLine) {
		t.Errorf("encaminhar: %v", err)
	}
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: chat, Text: "x", ReplyTo: id}); !errors.Is(err, errOwnLine) {
		t.Errorf("responder: %v", err)
	}
	if _, key := d.lastKey(chat, grupoJID, grupoJID); key != nil {
		t.Errorf("arquivar apontaria para a linha: %+v", key)
	}
}

func TestGrupoNovoApareceNaLista(t *testing.T) {
	d, cli := daemonComGrupo(t)
	novo := types.NewJID("120000000000000777", types.GroupServer)
	e := &events.JoinedGroup{Type: "new", Sender: &ana}
	e.JID, e.Name = novo, "Churrasco"
	d.onEvent(e)
	var c ipc.Chat
	for f := esperarEvento(cli, ipc.EvChat, time.Second); f != nil; f = esperarEvento(cli, ipc.EvChat, calma) {
		_ = json.Unmarshal(f.Data, &c)
	}
	if c.JID != novo.String() || c.Name != "Churrasco" || c.Unread != 0 || !d.st.Listable(novo.String()) {
		t.Fatalf("%+v", c)
	}
	msgs, _ := d.st.Messages(novo.String(), 10, 0)
	if len(msgs) != 1 || msgs[0].Text != "Ana adicionou você" {
		t.Fatalf("%+v", msgs)
	}
	// Já conhecido: as não lidas ficam.
	_ = d.st.SetUnread(novo.String(), 7)
	d.onEvent(e)
	if ch, _ := d.st.Chat(novo.String()); ch.Unread != 7 {
		t.Fatalf("zerou as não lidas: %d", ch.Unread)
	}
}

func TestCanaisPeloCelular(t *testing.T) {
	d, cli := daemonComGrupo(t)
	canal := types.NewJID("120000000000000555", types.NewsletterServer)
	e := &events.NewsletterJoin{}
	e.ID = canal
	e.ThreadMeta.Name.Text = "Notícias"
	d.onEvent(e)
	if !d.st.Listable(canal.String()) {
		t.Fatal("seguir no celular não mostrou o canal")
	}
	d.onEvent(&events.NewsletterMuteChange{ID: canal, Mute: types.NewsletterMuteOn})
	var c ipc.Chat
	f := esperarEvento(cli, ipc.EvChat, time.Second)
	if f == nil || json.Unmarshal(f.Data, &c) != nil || !c.Muted {
		t.Fatalf("silenciar: %+v", c)
	}
	d.onEvent(&events.NewsletterLeave{ID: canal})
	if d.st.Listable(canal.String()) {
		t.Fatal("deixar de seguir no celular não tirou o canal")
	}
}

func TestNomesAoVivo(t *testing.T) {
	d, cli := daemonComGrupo(t)
	ctx := context.Background()
	// O nome gravado no pareamento não pode mais mandar.
	_ = d.st.UpsertChat(anaJID, "Ana Velha", false, 1000, 0)
	_ = d.cli.Store.Contacts.PutContactName(ctx, ana, "Ana Nova", "Ana Nova")
	d.onEvent(&events.Contact{JID: ana, Action: &waSyncAction.ContactAction{FullName: proto.String("Ana Nova")}})
	f := esperarEvento(cli, ipc.EvNames, 3*time.Second)
	var names map[string]string
	if f == nil || json.Unmarshal(f.Data, &names) != nil || names[anaJID] != "Ana Nova" {
		t.Fatalf("nomes: %v", names)
	}
	var c ipc.Chat
	if f := esperarEvento(cli, ipc.EvChat, time.Second); f == nil || json.Unmarshal(f.Data, &c) != nil || c.Name != "Ana Nova" {
		t.Fatalf("lista: %+v", c)
	}
	// A carga completa da agenda vira um aviso só, e um reload da lista.
	for i := range 500 {
		j := types.NewJID(fmt.Sprintf("55119100%05d", i), types.DefaultUserServer)
		d.onEvent(&events.Contact{JID: j, FromFullSync: true, Action: &waSyncAction.ContactAction{}})
	}
	d.onEvent(&events.PushName{JID: bia})
	d.onEvent(&events.BusinessName{JID: caio})
	avisos, recargas := 0, 0
	limite := time.After(2 * time.Second)
loop:
	for {
		select {
		case f := <-cli.Events():
			switch f.Event {
			case ipc.EvNames:
				avisos++
			case ipc.EvReload:
				recargas++
			case ipc.EvChat:
				t.Fatal("um EvChat por contato da agenda")
			}
		case <-limite:
			break loop
		}
	}
	if avisos != 1 || recargas != 1 {
		t.Fatalf("avisos %d recargas %d", avisos, recargas)
	}
}

func TestAvisosDaConta(t *testing.T) {
	d, cli := daemonComGrupo(t)
	nota := func() string {
		f := esperarEvento(cli, ipc.EvStatus, time.Second)
		if f == nil {
			t.Fatal("nenhum EvStatus")
		}
		var st ipc.Status
		_ = json.Unmarshal(f.Data, &st)
		return st.Note
	}
	d.onEvent(&events.TemporaryBan{Code: events.TempBanBlockedByUsers, Expire: 90 * time.Minute})
	if n := nota(); !strings.Contains(n, "bloqueou") || !strings.Contains(n, "muita gente bloqueou você") || !strings.Contains(n, "1 h 30 min") {
		t.Fatalf("bloqueio: %q", n)
	}
	d.onEvent(&events.Disconnected{}) // continua avisado
	if n := nota(); n == "" {
		t.Fatal("o aviso sumiu ao cair a conexão")
	}
	d.setStatus("online")
	if n := nota(); n != "" {
		t.Fatalf("online com aviso velho: %q", n)
	}
	d.onEvent(&events.ClientOutdated{})
	if n := nota(); n != outdatedNote {
		t.Fatalf("versão velha: %q", n)
	}
	// Nome trocado no celular.
	d.cli.Store.PushName = "Novo Nome"
	d.onEvent(&events.PushNameSetting{})
	f := esperarEvento(cli, ipc.EvStatus, time.Second)
	var st ipc.Status
	if f == nil || json.Unmarshal(f.Data, &st) != nil || st.Name != "Novo Nome" {
		t.Fatalf("nome: %+v", st)
	}
	d.onEvent(&events.PrivacySettings{})
	if esperarEvento(cli, ipc.EvMe, time.Second) == nil {
		t.Fatal("privacidade trocada no celular não avisou")
	}
}

func TestMensagemIndecifravel(t *testing.T) {
	d, cli := daemonComGrupo(t)
	ctx := context.Background()
	info := func(id string) types.MessageInfo {
		return types.MessageInfo{ID: id, Timestamp: time.Now(), Type: "text",
			MessageSource: types.MessageSource{Chat: ana, Sender: ana}}
	}
	d.onEvent(&events.UndecryptableMessage{Info: info("m1")})
	d.onEvent(&events.UndecryptableMessage{Info: info("m1")}) // a retransmissão também falhou
	m, _, err := d.st.Message(anaJID, "m1")
	if err != nil || m.Kind != ipc.KindWaiting {
		t.Fatalf("%+v %v", m, err)
	}
	if esperarEvento(cli, ipc.EvMessage, time.Second) == nil {
		t.Fatal("a TUI não soube")
	}
	if f := esperarEvento(cli, ipc.EvMessage, calma); f != nil {
		t.Fatal("repetiu a linha")
	}
	// Chegou: troca no lugar, sem mensagem nova.
	d.onMessage(ctx, &events.Message{Info: info("m1"), Message: &waE2E.Message{Conversation: proto.String("oi")}}, true)
	if f := esperarEvento(cli, ipc.EvUpdate, time.Second); f == nil || !strings.Contains(string(f.Data), `"text":"oi"`) {
		t.Fatalf("não trocou: %v", f)
	}
	if f := esperarEvento(cli, ipc.EvMessage, calma); f != nil {
		t.Fatal("a retransmissão virou mensagem nova")
	}
	if c, _ := d.st.Chat(anaJID); c.Unread != 1 || c.LastText != "oi" {
		t.Fatalf("contador: %+v", c)
	}
	// A retransmissão era uma reação: a linha sai.
	d.onEvent(&events.UndecryptableMessage{Info: info("m2")})
	d.onMessage(ctx, &events.Message{Info: info("m2"), Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key: d.cli.BuildMessageKey(ana, ana, "m1"), Text: proto.String("❤️")}}}, true)
	if _, _, err := d.st.Message(anaJID, "m2"); err == nil {
		t.Fatal("a linha ficou")
	}
	if c, _ := d.st.Chat(anaJID); c.Unread != 1 || c.LastText != "oi" {
		t.Fatalf("depois da reação: %+v", c)
	}
	// Nem tudo vira linha.
	oculta := info("m3")
	d.onEvent(&events.UndecryptableMessage{Info: oculta, DecryptFailMode: events.DecryptFailHide})
	par := info("m4")
	par.Category = "peer"
	d.onEvent(&events.UndecryptableMessage{Info: par})
	st := info("m5")
	st.Chat = types.StatusBroadcastJID
	d.onEvent(&events.UndecryptableMessage{Info: st})
	for _, id := range []string{"m3", "m4", "m5"} {
		if _, _, err := d.st.Message(anaJID, id); err == nil {
			t.Errorf("%s virou linha", id)
		}
	}
	if _, _, err := d.st.Message(statusChat, "m5"); err == nil {
		t.Error("status indecifrável virou status")
	}
	// Visualização única não virá: marcador, não espera.
	d.onEvent(&events.UndecryptableMessage{Info: info("m6"), IsUnavailable: true, UnavailableType: events.UnavailableTypeViewOnce})
	if m, _, _ := d.st.Message(anaJID, "m6"); m.Kind != "other" || m.Text != "[visualização única]" {
		t.Errorf("visualização única: %+v", m)
	}
}

// Depois do bloqueio temporário o whatsmeow não reconecta: o daemon agenda a
// volta para o fim do bloqueio, mais a folga.
func TestBloqueioTemporarioReconectaNoFim(t *testing.T) {
	banJitter = func() time.Duration { return 20 * time.Millisecond }
	t.Cleanup(func() { banJitter = func() time.Duration { return 5 * time.Second } })
	d, _ := daemonComGrupo(t)
	t.Cleanup(d.stopConnecting)
	voltou := make(chan time.Time, 1)
	d.connectFn = func() error { voltou <- time.Now(); return nil }
	inicio := time.Now()
	d.onEvent(&events.TemporaryBan{Code: events.TempBanBlockedByUsers, Expire: 100 * time.Millisecond})
	select {
	case at := <-voltou:
		if at.Sub(inicio) < 100*time.Millisecond {
			t.Fatalf("reconectou depois de %v, antes do fim do bloqueio", at.Sub(inicio))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("não reconectou depois do bloqueio")
	}
}

func TestAvisosDeConexao(t *testing.T) {
	d, cli := daemonComGrupo(t)
	estado := func() ipc.Status {
		f := esperarEvento(cli, ipc.EvStatus, time.Second)
		if f == nil {
			t.Fatal("nenhum EvStatus")
		}
		var st ipc.Status
		_ = json.Unmarshal(f.Data, &st)
		return st
	}
	d.onEvent(&events.StreamReplaced{})
	if st := estado(); st.State != "offline" || !strings.Contains(st.Note, "assumiu esta sessão") {
		t.Fatalf("sessão trocada: %+v", st)
	}
	d.onEvent(&events.ConnectFailure{Reason: 500, Message: "xyz"})
	if st := estado(); st.State != "offline" || !strings.Contains(st.Note, "500") || !strings.Contains(st.Note, "xyz") {
		t.Fatalf("conexão recusada: %+v", st)
	}
	d.onEvent(&events.KeepAliveTimeout{})
	if st := estado(); st.State != "connecting" {
		t.Fatalf("sem resposta do servidor: %+v", st)
	}
	d.onEvent(&events.KeepAliveRestored{})
	if st := estado(); st.State != "online" || st.Note != "" {
		t.Fatalf("voltou: %+v", st)
	}
}
