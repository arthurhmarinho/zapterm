package wa

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

var canalJID = types.NewJID("120000000000000009", types.NewsletterServer)

// de monta o remetente de um evento em chat.
func de(chat, quem types.JID) types.MessageSource {
	return types.MessageSource{Chat: chat, Sender: quem, IsFromMe: quem.User == euJID.User, IsGroup: chat.Server == types.GroupServer}
}

func evento(id string, src types.MessageSource, quando time.Time, msg *waE2E.Message) *events.Message {
	return &events.Message{Info: types.MessageInfo{ID: id, MessageSource: src, Timestamp: quando}, Message: msg}
}

func textoE2E(s string) *waE2E.Message { return &waE2E.Message{Conversation: proto.String(s)} }

func revogar(alvo string) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String(alvo)}}}
}

// editar vem embrulhado como de verdade (editedMessage).
func editar(alvo string, novo *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String(alvo)}, EditedMessage: novo}}}}
}

// admins faz o grupo responder com estes admins (sem erro).
func admins(d *Daemon, js ...types.JID) {
	d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
		g := &types.GroupInfo{Participants: []types.GroupParticipant{{JID: caio}}}
		for _, j := range js {
			g.Participants = append(g.Participants, types.GroupParticipant{JID: j, IsAdmin: true})
		}
		return g, nil
	}
}

func comCache(t *testing.T, d *Daemon, js ...types.JID) {
	t.Helper()
	admins(d, js...)
	if _, err := d.groupState(context.Background(), grupoJID.String()); err != nil {
		t.Fatal(err)
	}
}

func mensagem(t *testing.T, d *Daemon, chat types.JID, id string) (ipc.Message, *waE2E.Message) {
	t.Helper()
	m, raw, err := d.st.Message(chat.String(), id)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	var pm waE2E.Message
	if err := proto.Unmarshal(raw, &pm); err != nil {
		t.Fatal(err)
	}
	return m, &pm
}

func ate(t *testing.T, o string, cond func() bool) {
	t.Helper()
	fim := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(fim) {
			t.Fatal(o)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func rapido(t *testing.T) {
	antes := adminRetry
	adminRetry = []time.Duration{0, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { adminRetry = antes })
}

// limparGrupo: o cache de admins é do processo todo.
func limparGrupo(t *testing.T, d *Daemon) {
	d.groupChanged(grupoJID.String())
	t.Cleanup(func() { d.groupChanged(grupoJID.String()) })
}

func TestQuemPodeMudarAMensagem(t *testing.T) {
	ctx := context.Background()
	lidAna := types.NewJID("300000000000001", types.HiddenUserServer)
	lidEu := types.NewJID("300000000000000", types.HiddenUserServer)
	casos := []struct {
		nome        string
		chat        types.JID
		autor       types.JID
		quem        types.JID
		prep        func(*testing.T, *Daemon)
		edita, tira bool
	}{
		{"individual: o autor", ana, ana, ana, nil, true, true},
		{"individual: o outro mexe na sua", ana, euJID, ana, nil, false, false},
		{"individual: você mexe na do outro", ana, ana, euJID, nil, false, false},
		{"individual: você em outro aparelho", ana, euJID, types.NewADJID(euJID.User, 0, 9), nil, true, true},
		{"individual: outro aparelho do autor", ana, ana, types.NewADJID(ana.User, 0, 3), nil, true, true},
		{"grupo: o autor", grupoJID, ana, ana, func(t *testing.T, d *Daemon) { comCache(t, d) }, true, true},
		{"grupo: um membro", grupoJID, ana, bia, func(t *testing.T, d *Daemon) { comCache(t, d) }, false, false},
		{"grupo: um membro mexe na sua", grupoJID, euJID, bia, func(t *testing.T, d *Daemon) { comCache(t, d) }, false, false},
		{"grupo: admin", grupoJID, ana, bia, func(t *testing.T, d *Daemon) { comCache(t, d, bia) }, false, true},
		{"grupo: admin apaga a sua", grupoJID, euJID, bia, func(t *testing.T, d *Daemon) { comCache(t, d, bia) }, false, true},
		{"grupo: você, admin, em outro aparelho", grupoJID, ana, euJID, func(t *testing.T, d *Daemon) { comCache(t, d, euJID) }, false, true},
		{"grupo: você, sem ser admin", grupoJID, ana, euJID, func(t *testing.T, d *Daemon) { comCache(t, d) }, false, false},
		{"grupo: admin conhecido pelo LID", grupoJID, bia, ana, func(t *testing.T, d *Daemon) {
			_ = d.cli.Store.LIDs.PutLIDMapping(ctx, lidAna, ana)
			comCache(t, d, lidAna)
		}, false, true},
		{"status: quem postou", types.StatusBroadcastJID, ana, ana, nil, true, true},
		{"status: outro contato", types.StatusBroadcastJID, ana, bia, nil, false, false},
		{"status: outro contato mexe no seu", types.StatusBroadcastJID, euJID, bia, nil, false, false},
		{"canal", canalJID, canalJID, canalJID, nil, true, true},
		{"canal: o que você publicou", canalJID, euJID, canalJID, nil, true, true},
		{"LID no banco, número no evento", grupoJID, lidAna, ana, func(t *testing.T, d *Daemon) {
			comCache(t, d)
			_ = d.cli.Store.LIDs.PutLIDMapping(ctx, lidAna, ana)
		}, true, true},
		{"número no banco, LID no evento", grupoJID, ana, lidAna, func(t *testing.T, d *Daemon) {
			comCache(t, d)
			_ = d.cli.Store.LIDs.PutLIDMapping(ctx, lidAna, ana)
		}, true, true},
		{"LID de outra pessoa", grupoJID, bia, lidAna, func(t *testing.T, d *Daemon) {
			comCache(t, d)
			_ = d.cli.Store.LIDs.PutLIDMapping(ctx, lidAna, ana)
		}, false, false},
		{"o seu LID não é de outra pessoa", grupoJID, euJID, bia, func(t *testing.T, d *Daemon) {
			comCache(t, d)
			d.cli.Store.LID = lidEu
		}, false, false},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			d, _ := daemonComGrupo(t)
			limparGrupo(t, d)
			if c.prep != nil {
				c.prep(t, d)
			}
			for _, id := range []string{"e", "r"} {
				raw, _ := proto.Marshal(textoE2E("original"))
				if _, err := d.st.SaveMessage(ipc.Message{ID: id, Chat: c.chat.String(), Sender: c.autor.String(),
					FromMe: c.autor == euJID, TS: time.Now().UnixMilli(), Kind: "text", Text: "original"}, raw, true, false); err != nil {
					t.Fatal(err)
				}
			}
			// A chave diz que é do próprio alvo: não pode valer.
			forja := func(m *waE2E.Message) *waE2E.Message {
				if pm := unwrapContent(m).GetProtocolMessage(); pm != nil {
					pm.Key.FromMe, pm.Key.Participant = proto.Bool(true), proto.String(c.autor.String())
					pm.Key.RemoteJID = proto.String(c.chat.String())
				}
				return m
			}
			d.onMessage(ctx, evento("x1", de(c.chat, c.quem), time.Now(), forja(editar("e", textoE2E("trocado")))), true)
			d.onMessage(ctx, evento("x2", de(c.chat, c.quem), time.Now(), forja(revogar("r"))), true)
			if m, _ := mensagem(t, d, c.chat, "e"); (m.Text == "trocado") != c.edita {
				t.Errorf("edição: %+v", m)
			}
			if m, _, _ := d.st.Message(c.chat.String(), "r"); (m.Kind == "revoked") != c.tira {
				t.Errorf("remoção: %+v", m)
			}
		})
	}
}

func TestSenderAltIdentificaOAutor(t *testing.T) {
	d, _ := daemonComGrupo(t)
	limparGrupo(t, d)
	comCache(t, d)
	lid := types.NewJID("300000000000005", types.HiddenUserServer)
	d.st.SaveMessage(ipc.Message{ID: "a", Chat: grupoJID.String(), Sender: lid.String(), TS: 1, Kind: "text", Text: "oi"}, nil, true, false)
	src := de(grupoJID, bia)
	src.SenderAlt = lid
	d.onMessage(context.Background(), evento("x", src, time.Now(), revogar("a")), true)
	if m, _, _ := d.st.Message(grupoJID.String(), "a"); m.Kind != "revoked" {
		t.Fatalf("%+v", m)
	}
}

func TestExAdminNaoApaga(t *testing.T) {
	rapido(t)
	d, _ := daemonComGrupo(t)
	limparGrupo(t, d)
	comCache(t, d, bia)
	chat := grupoJID.String()
	d.st.SaveMessage(ipc.Message{ID: "a", Chat: chat, Sender: ana.String(), TS: 1, Kind: "text", Text: "oi"}, nil, true, false)
	admins(d) // bia deixou de ser
	d.onEvent(&events.GroupInfo{JID: grupoJID, Timestamp: time.Now(), Demote: []types.JID{bia}})
	d.onMessage(context.Background(), evento("x", de(grupoJID, bia), time.Now(), revogar("a")), true)
	ate(t, "a consulta não terminou", func() bool { d.changeMu.Lock(); defer d.changeMu.Unlock(); return len(d.adminWait) == 0 })
	if m, _, _ := d.st.Message(chat, "a"); m.Kind != "text" {
		t.Fatalf("ex-admin apagou: %+v", m)
	}
}

// Sem cache a rede não entra no handler; a espera não atrapalha o que vem
// depois, tenta de novo e, se falhar, nada muda.
func TestAdminSemCache(t *testing.T) {
	ctx := context.Background()
	montar := func(t *testing.T) (*Daemon, string) {
		rapido(t)
		d, _ := daemonComGrupo(t)
		limparGrupo(t, d)
		d.st.SaveMessage(ipc.Message{ID: "a", Chat: grupoJID.String(), Sender: ana.String(), TS: 1, Kind: "text", Text: "oi"}, nil, true, false)
		return d, grupoJID.String()
	}
	espera := func(t *testing.T, d *Daemon) {
		t.Helper()
		ate(t, "a espera não terminou", func() bool { d.changeMu.Lock(); defer d.changeMu.Unlock(); return len(d.adminWait) == 0 })
	}
	t.Run("não prende o handler", func(t *testing.T) {
		d, chat := montar(t)
		solta := make(chan struct{})
		d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
			<-solta
			return &types.GroupInfo{Participants: []types.GroupParticipant{{JID: bia, IsSuperAdmin: true}}}, nil
		}
		d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), revogar("a")), true)
		// Enquanto isso o autor edita: entra na hora e a remoção vence depois.
		d.onMessage(ctx, evento("y", de(grupoJID, ana), time.Now(), editar("a", textoE2E("oi!"))), true)
		if m, _, _ := d.st.Message(chat, "a"); m.Text != "oi!" {
			t.Fatalf("a edição esperou: %+v", m)
		}
		close(solta)
		espera(t, d)
		if m, _, _ := d.st.Message(chat, "a"); m.Kind != "revoked" {
			t.Fatalf("%+v", m)
		}
	})
	t.Run("tenta de novo", func(t *testing.T) {
		d, chat := montar(t)
		var n atomic.Int32
		d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
			if n.Add(1) < 3 {
				return nil, errors.New("sem rede")
			}
			return &types.GroupInfo{Participants: []types.GroupParticipant{{JID: bia, IsAdmin: true}}}, nil
		}
		d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), revogar("a")), true)
		espera(t, d)
		if m, _, _ := d.st.Message(chat, "a"); m.Kind != "revoked" || n.Load() != 3 {
			t.Fatalf("%+v %d", m, n.Load())
		}
	})
	t.Run("o grupo mudou durante a consulta", func(t *testing.T) {
		d, chat := montar(t)
		var n atomic.Int32
		d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
			g := &types.GroupInfo{Participants: []types.GroupParticipant{{JID: bia, IsAdmin: true}}}
			if n.Add(1) == 1 {
				d.groupChanged(chat) // rebaixada no meio
				return g, nil
			}
			return &types.GroupInfo{Participants: []types.GroupParticipant{{JID: bia}}}, nil
		}
		d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), revogar("a")), true)
		espera(t, d)
		if m, _, _ := d.st.Message(chat, "a"); m.Kind != "text" {
			t.Fatalf("valeu a resposta velha: %+v", m)
		}
	})
	t.Run("falhou: nada muda", func(t *testing.T) {
		d, chat := montar(t)
		var n atomic.Int32
		d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
			n.Add(1)
			return nil, errors.New("sem rede")
		}
		for range 5 { // várias remoções, uma consulta só por vez
			d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), revogar("a")), true)
		}
		espera(t, d)
		if m, _, _ := d.st.Message(chat, "a"); m.Kind != "text" {
			t.Fatalf("%+v", m)
		}
		if got := int(n.Load()); got > 5*len(adminRetry) || got < len(adminRetry) {
			t.Fatalf("consultas: %d", got)
		}
		if l, _ := d.st.TakePendingChanges(chat, "a"); len(l) != 0 {
			t.Fatalf("ficou pendente: %+v", l)
		}
	})
	t.Run("retoma ao subir", func(t *testing.T) {
		d, chat := montar(t)
		e := evento("x", de(grupoJID, bia), time.Now(), revogar("a"))
		d.keepChange(e, chat, "a")
		admins(d, bia)
		d.resumeChanges(ctx)
		ate(t, "não retomou", func() bool { m, _, _ := d.st.Message(chat, "a"); return m.Kind == "revoked" })
	})
}

func TestLinhaDoZaptermNaoMudaPorMensagem(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonQueAnota(t)
	d.st.SaveMessage(ipc.Message{ID: "call-1", Chat: anaJID, Sender: anaJID, TS: 1, Kind: "other", Text: "📞"}, nil, false, false)
	d.st.SaveMessage(ipc.Message{ID: "sys-1", Chat: anaJID, TS: 1, Kind: ipc.KindSystem, Text: "entrou"}, nil, false, false)
	for _, id := range []string{"call-1", "sys-1", "call-2"} {
		d.onMessage(ctx, evento("x"+id, de(ana, ana), time.Now(), editar(id, textoE2E("y"))), true)
		d.onMessage(ctx, evento("z"+id, de(ana, ana), time.Now(), revogar(id)), true)
	}
	if m, _, _ := d.st.Message(anaJID, "call-1"); m.Text != "📞" {
		t.Fatalf("%+v", m)
	}
	if m, _, _ := d.st.Message(anaJID, "sys-1"); m.Text != "entrou" {
		t.Fatalf("%+v", m)
	}
	// A chamada que ainda nem chegou também não fica marcada.
	d.applyUpdate(anaJID, "call-1", "other", "📞 perdida", false, true)
	if m, _, _ := d.st.Message(anaJID, "call-1"); m.Text != "📞 perdida" {
		t.Fatalf("o próprio zapterm não muda a linha: %+v", m)
	}
	if l, _ := d.st.TakePendingChanges(anaJID, "call-2"); len(l) != 0 {
		t.Fatalf("pendente: %+v", l)
	}
}

func TestEstadoFinal(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonQueAnota(t)
	base := time.Now().Add(-time.Hour)
	receber := func(id string) {
		d.onMessage(ctx, evento(id, de(ana, ana), base, textoE2E("um")), true)
	}
	texto := func(id string) ipc.Message { m, _ := mensagem(t, d, ana, id); return m }

	receber("a")
	d.onMessage(ctx, evento("x", de(ana, ana), base.Add(20*time.Second), editar("a", textoE2E("três"))), true)
	d.onMessage(ctx, evento("y", de(ana, ana), base.Add(10*time.Second), editar("a", textoE2E("dois"))), true)
	if m, pm := mensagem(t, d, ana, "a"); m.Text != "três" || pm.GetConversation() != "três" || !m.Edited {
		t.Fatalf("a velha venceu: %+v", m)
	}
	// Relógio no futuro: aplica, mas não trava as próximas.
	receber("b")
	d.onMessage(ctx, evento("x", de(ana, ana), time.Now().Add(48*time.Hour), editar("b", textoE2E("futuro"))), true)
	time.Sleep(5 * time.Millisecond)
	d.onMessage(ctx, evento("y", de(ana, ana), time.Now().Add(time.Second), editar("b", textoE2E("depois"))), true)
	if m := texto("b"); m.Text != "depois" {
		t.Fatalf("%+v", m)
	}
	// Apagada é definitivo, até para quem escreveu.
	d.onMessage(ctx, evento("z", de(ana, ana), base.Add(30*time.Second), revogar("a")), true)
	d.onMessage(ctx, evento("w", de(ana, ana), base.Add(40*time.Second), editar("a", textoE2E("voltou"))), true)
	receber("a")
	if m, raw, _ := d.st.Message(anaJID, "a"); m.Kind != "revoked" || m.Text != "" || len(raw) != 0 || m.HasRaw {
		t.Fatalf("%+v %d", m, len(raw))
	}
	// Reação atrasada não volta.
	d.onMessage(ctx, reacao(d, ana, ana, "a", "❤️"), true)
	if rs, _ := d.st.Reactions(anaJID, []string{"a"}, ""); len(rs) != 0 {
		t.Fatalf("%+v", rs)
	}
}

func TestMudancaAntesDaMensagem(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonQueAnota(t)
	d.avatars = newAvatars(&fotosFalsas{})
	d.avatars.limiter.Reset(time.Millisecond)
	vistas := notificacoes(d)
	base := time.Now().Add(-time.Hour)
	ed := func(id string, quem types.JID, s string, seg int, alvo string) {
		d.onMessage(ctx, evento(id, de(ana, quem), base.Add(time.Duration(seg)*time.Second), editar(alvo, textoE2E(s))), true)
	}
	// Fora de ordem e com uma de quem não pode.
	ed("e2", ana, "segunda", 20, "a")
	ed("e1", ana, "primeira", 10, "a")
	ed("e3", euJID, "forjada", 30, "a")
	if _, _, err := d.st.Message(anaJID, "a"); err == nil {
		t.Fatal("a mudança virou mensagem")
	}
	d.onMessage(ctx, evento("a", de(ana, ana), base, textoE2E("um")), true)
	if m, pm := mensagem(t, d, ana, "a"); m.Text != "segunda" || pm.GetConversation() != "segunda" {
		t.Fatalf("%+v", m)
	}
	// Apagada antes de chegar.
	vistas()
	d.onMessage(ctx, evento("r", de(ana, ana), base.Add(time.Minute), revogar("b")), true)
	d.onMessage(ctx, evento("b", de(ana, ana), base, textoE2E("segredo")), true)
	if m, raw, _ := d.st.Message(anaJID, "b"); m.Kind != "revoked" || len(raw) != 0 {
		t.Fatalf("%+v", m)
	}
	if got := vistas(); len(got) != 0 {
		t.Fatalf("notificou o que já estava apagado: %q", got)
	}
	// Aguardando: a edição espera o conteúdo; a remoção vale na hora.
	for _, id := range []string{"w1", "w2"} {
		d.onEvent(&events.UndecryptableMessage{Info: types.MessageInfo{ID: id, Type: "text", Timestamp: base, MessageSource: de(ana, ana)}})
	}
	ed("e4", ana, "corrigida", 50, "w1")
	if m, _, _ := d.st.Message(anaJID, "w1"); m.Kind != ipc.KindWaiting {
		t.Fatalf("%+v", m)
	}
	d.onMessage(ctx, evento("w1", de(ana, ana), base, textoE2E("errada")), true)
	if m, pm := mensagem(t, d, ana, "w1"); m.Text != "corrigida" || pm.GetConversation() != "corrigida" {
		t.Fatalf("%+v", m)
	}
	d.onMessage(ctx, evento("r2", de(ana, ana), base, revogar("w2")), true)
	d.onMessage(ctx, evento("w2", de(ana, ana), base, textoE2E("segredo")), true)
	if m, raw, _ := d.st.Message(anaJID, "w2"); m.Kind != "revoked" || len(raw) != 0 {
		t.Fatalf("a retransmissão ressuscitou: %+v", m)
	}
}

func TestEdicaoTrocaOProtobuf(t *testing.T) {
	ctx := context.Background()
	d, saiu := daemonQueAnota(t)
	orig := &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("antigo"), ContextInfo: &waE2E.ContextInfo{
			StanzaID: proto.String("q"), Participant: proto.String(anaJID), QuotedMessage: textoE2E("citada"),
			Expiration: proto.Uint32(86400), IsForwarded: proto.Bool(true), MentionedJID: []string{bia.String()}}},
		MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte("segredo")},
	}
	d.onMessage(ctx, evento("a", de(ana, ana), time.Now(), orig), true)
	antes, _ := mensagem(t, d, ana, "a")
	d.onMessage(ctx, evento("x", de(ana, ana), time.Now(), editar("a", textoE2E("novo"))), true)
	m, pm := mensagem(t, d, ana, "a")
	ci := contextInfo(pm)
	if m.Text != "novo" || pm.GetExtendedTextMessage().GetText() != "novo" || ci.GetStanzaID() != "q" || ci.GetExpiration() != 86400 ||
		!ci.GetIsForwarded() || len(ci.GetMentionedJID()) != 0 || string(pm.GetMessageContextInfo().GetMessageSecret()) != "segredo" {
		t.Fatalf("%+v\n%v", m, pm)
	}
	if m.Expires == 0 || m.Expires != antes.Expires || m.Quote == nil || m.Quote.Text != "citada" {
		t.Fatalf("prazo e citação: %+v", m)
	}
	// Encaminhar e citar levam o texto novo.
	d.st.SaveMessage(ipc.Message{ID: "z", Chat: bia.String(), TS: 1, Kind: "text", Text: "oi"}, nil, false, false)
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpForward, Chat: bia.String(), SrcChat: anaJID, Msg: "a"}); err != nil {
		t.Fatal(err)
	}
	if got := (*saiu)[0].msg.GetExtendedTextMessage().GetText(); got != "novo" {
		t.Fatalf("encaminhou %q", got)
	}
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "resposta", ReplyTo: "a"}); err != nil {
		t.Fatal(err)
	}
	if got := (*saiu)[1].msg.GetExtendedTextMessage().GetContextInfo().GetQuotedMessage().GetExtendedTextMessage().GetText(); got != "novo" {
		t.Fatalf("citou %q", got)
	}
}

func TestSuaEdicaoTrocaOProtobuf(t *testing.T) {
	d, saiu := daemonQueAnota(t)
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "antigo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpEdit, Chat: anaJID, Msg: "novo", Text: "trocado"}); err != nil {
		t.Fatal(err)
	}
	if m, pm := mensagem(t, d, ana, "novo"); m.Text != "trocado" || pm.GetConversation() != "trocado" || !m.Edited {
		t.Fatalf("%+v %v", m, pm)
	}
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpForward, Chat: bia.String(), SrcChat: anaJID, Msg: "novo"}); err != nil {
		t.Fatal(err)
	}
	if got := (*saiu)[2].msg.GetExtendedTextMessage().GetText(); got != "trocado" {
		t.Fatalf("encaminhou %q", got)
	}
}

// A legenda editada mantém o arquivo.
func TestEdicaoDaLegendaMantemOArquivo(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonQueAnota(t)
	foto := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("praia"), MediaKey: []byte("k"),
		DirectPath: proto.String("/v/x"), FileSHA256: []byte("sha")}}
	d.onMessage(ctx, evento("f", de(ana, ana), time.Now(), foto), true)
	base, _ := mediaBase("f")
	for _, s := range []string{".jpg", ".thumb.png"} {
		_ = os.WriteFile(base+s, []byte("x"), 0o600)
	}
	d.onMessage(ctx, evento("x", de(ana, ana), time.Now(), editar("f", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("serra")}})), true)
	m, pm := mensagem(t, d, ana, "f")
	if m.Kind != "image" || m.Text != "[imagem] serra" || string(pm.GetImageMessage().GetMediaKey()) != "k" {
		t.Fatalf("%+v %v", m, pm)
	}
	if _, err := os.Stat(base + ".jpg"); err != nil {
		t.Fatal("a foto saiu do cache")
	}
	if _, err := os.Stat(base + ".thumb.png"); err == nil {
		t.Fatal("a miniatura velha ficou")
	}
}

func TestApagadaNaoDeixaNada(t *testing.T) {
	ctx := context.Background()
	for _, minha := range []bool{false, true} {
		d, _ := daemonQueAnota(t)
		autor := ana
		if minha {
			autor = euJID
		}
		audio := &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true), MediaKey: []byte("k"),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("q"), QuotedMessage: textoE2E("citada")}}}
		d.onMessage(ctx, evento("a", de(ana, autor), time.Now(), audio), true)
		_ = d.st.SetTranscript(anaJID, "a", "oi")
		_ = d.st.SetReaction(anaJID, "a", anaJID, "❤️", 1)
		base, _ := mediaBase("a")
		for _, s := range []string{".ogg", ".preview.png", ".thumb.png", ".link.png"} {
			_ = os.WriteFile(base+s, []byte("x"), 0o600)
		}
		_ = os.MkdirAll(base+".anim", 0o700)
		_ = os.WriteFile(base+".anim/000.png", []byte("x"), 0o600)
		_ = os.WriteFile(base+"b.ogg", []byte("x"), 0o600) // de outra mensagem ("ab")
		if minha {
			if _, err := d.handle(1, ipc.Request{Op: ipc.OpRevoke, Chat: anaJID, Msg: "a"}); err != nil {
				t.Fatal(err)
			}
		} else {
			d.onMessage(ctx, evento("r", de(ana, ana), time.Now(), revogar("a")), true)
		}
		m, raw, _ := d.st.Message(anaJID, "a")
		if m.Kind != "revoked" || len(raw) != 0 || m.Quote != nil {
			t.Fatalf("%+v", m)
		}
		if len(d.st.Transcripts(anaJID, []string{"a"})) != 0 {
			t.Fatal("a transcrição ficou")
		}
		if rs, _ := d.st.Reactions(anaJID, []string{"a"}, ""); len(rs) != 0 {
			t.Fatal("as reações ficaram")
		}
		dir, _ := os.ReadDir(strings.TrimSuffix(base, "/a"))
		if len(dir) != 1 || dir[0].Name() != "ab.ogg" {
			t.Fatalf("cache: %v", dir)
		}
		_ = d.st.SetTranscript(anaJID, "a", "voltou")
		if len(d.st.Transcripts(anaJID, []string{"a"})) != 0 {
			t.Fatal("a transcrição voltou")
		}
		for _, r := range []ipc.Request{
			{Op: ipc.OpMedia, Chat: anaJID, Msg: "a"},
			{Op: ipc.OpSend, Chat: anaJID, Text: "x", ReplyTo: "a"},
			{Op: ipc.OpForward, Chat: anaJID, SrcChat: anaJID, Msg: "a"},
			{Op: ipc.OpSendSticker, Chat: anaJID, SrcChat: anaJID, Msg: "a"},
			{Op: ipc.OpReact, Chat: anaJID, Msg: "a", Text: "👍"},
			{Op: ipc.OpEdit, Chat: anaJID, Msg: "a", Text: "x"},
			{Op: ipc.OpPin, Chat: anaJID, Msg: "a", Seconds: 86400},
			{Op: ipc.OpTranscribe, Chat: anaJID, Msg: "a"},
		} {
			if _, err := d.handle(1, r); err == nil {
				t.Errorf("%s aceitou", r.Op)
			}
		}
	}
}

// O cache é por ID: a de outra conversa com o mesmo ID fica.
func TestApagadaNaoTiraAMidiaDeOutra(t *testing.T) {
	ctx := context.Background()
	for outro, fica := range map[string]bool{"a_b": true, "a.b": true, "a-b": false} {
		d, _ := daemonQueAnota(t)
		d.st.SaveMessage(ipc.Message{ID: "a_b", Chat: anaJID, Sender: anaJID, TS: 1, Kind: "image"}, nil, false, false)
		d.st.SaveMessage(ipc.Message{ID: outro, Chat: bia.String(), Sender: bia.String(), TS: 1, Kind: "image"}, nil, false, false)
		base, _ := mediaBase("a_b")
		_ = os.WriteFile(base+".jpg", []byte("x"), 0o600)
		d.onMessage(ctx, evento("r", de(ana, ana), time.Now(), revogar("a_b")), true)
		if _, err := os.Stat(base + ".jpg"); (err == nil) != fica {
			t.Errorf("%s: ficou %v", outro, err == nil)
		}
		d.onMessage(ctx, evento("r", de(bia, bia), time.Now(), revogar(outro)), true)
		if _, err := os.Stat(base + ".jpg"); err == nil {
			t.Errorf("%s: sem dono e ficou", outro)
		}
	}
}

// Histórico: o whatsmeow entrega a edição como mensagem com o ID do alvo.
func TestEdicaoDoHistorico(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonQueAnota(t)
	web := func(id string, m *waE2E.Message, ts time.Time) *events.Message {
		t.Helper()
		e, err := d.cli.ParseWebMessage(ana, &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: proto.String(id),
			RemoteJID: proto.String(anaJID)}, Message: m, MessageTimestamp: proto.Uint64(uint64(ts.Unix()))})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	base := time.Now().Add(-time.Hour)
	// A edição sozinha vira a mensagem.
	d.onMessage(ctx, web("x", editar("a", textoE2E("editada")), base), false)
	if m, pm := mensagem(t, d, ana, "a"); m.Text != "editada" || pm.GetConversation() != "editada" {
		t.Fatalf("%+v", m)
	}
	// Por cima de uma guardada sem protobuf: texto e protobuf mudam juntos.
	d.st.SaveMessage(ipc.Message{ID: "b", Chat: anaJID, Sender: anaJID, TS: 5, Kind: "text", Text: "velha"}, nil, false, false)
	d.onMessage(ctx, web("y", editar("b", textoE2E("nova")), base), false)
	if m, pm := mensagem(t, d, ana, "b"); m.Text != "nova" || pm.GetConversation() != "nova" {
		t.Fatalf("%+v %v", m, pm)
	}
	d.onMessage(ctx, web("b", textoE2E("velha"), base), false)
	if m, pm := mensagem(t, d, ana, "b"); m.Text != "nova" || pm.GetConversation() != "nova" {
		t.Fatalf("%+v %v", m, pm)
	}
	// Apagada não volta pelo histórico.
	d.onMessage(ctx, evento("r", de(ana, ana), time.Now(), revogar("b")), true)
	d.onMessage(ctx, web("y", editar("b", textoE2E("nova")), time.Now()), false)
	if m, raw, _ := d.st.Message(anaJID, "b"); m.Kind != "revoked" || len(raw) != 0 {
		t.Fatalf("%+v", m)
	}
}
