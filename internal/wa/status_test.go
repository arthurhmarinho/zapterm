package wa

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// envio anotado por um daemon que não fala com ninguém.
type envio struct {
	para types.JID
	msg  *waE2E.Message
}

func daemonQueAnota(t *testing.T) (*Daemon, *[]envio) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	d, _ := daemonPareado(t)
	var out []envio
	d.sendFn = func(_ context.Context, jid types.JID, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
		out = append(out, envio{jid, msg})
		return whatsmeow.SendResponse{ID: "novo", Timestamp: time.Now()}, nil
	}
	return d, &out
}

func statusDe(id, texto string, quando time.Time) *events.Message {
	ana, _ := types.ParseJID(anaJID)
	return &events.Message{Info: types.MessageInfo{ID: id, Timestamp: quando,
		MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: ana}},
		Message: &waE2E.Message{Conversation: proto.String(texto)}}
}

// Todas as operações: com Chat nos status, só mídia e "quem viu" passam, e
// nada sai para a lista.
func TestNadaPublicaNoStatusPorEngano(t *testing.T) {
	ops := opsDoProtocolo(t)
	if len(ops) < 60 {
		t.Fatalf("achei só %d operações", len(ops))
	}
	liberadas := map[string]bool{ipc.OpMedia: true, ipc.OpMsgInfo: true, ipc.OpHello: true}
	for _, op := range ops {
		if op == ipc.OpShutdown {
			continue
		}
		for _, chat := range []string{"status@broadcast", "status:3@broadcast", " status@broadcast "} {
			d, saiu := daemonQueAnota(t)
			d.onMessage(context.Background(), statusDe("s1", "oi", time.Now()), true)
			_, err := d.handle(1, ipc.Request{Op: op, Chat: chat, Msg: "s1", Text: "x", Options: []string{"x"},
				Path: "/nao/existe", Paths: []string{"/a", "/b"}, SrcChat: anaJID})
			if !liberadas[op] && !errors.Is(err, errStatusSend) {
				t.Errorf("%s em %q: %v", op, chat, err)
			}
			if len(*saiu) != 0 {
				t.Errorf("%s em %q publicou: %+v", op, chat, *saiu)
			}
		}
	}
}

// Por baixo do handle também: cada função que envia recusa a lista.
func TestQuemEnviaRecusaAListaDosStatus(t *testing.T) {
	ctx := context.Background()
	const st = "status@broadcast"
	casos := map[string]func(*Daemon) error{
		"sendMessage": func(d *Daemon) error {
			_, err := d.sendMessage(ctx, types.StatusBroadcastJID, &waE2E.Message{})
			return err
		},
		"sendAndStore": func(d *Daemon) error {
			_, err := d.sendAndStore(ctx, types.StatusBroadcastJID, &waE2E.Message{}, ipc.Message{}, nil)
			return err
		},
		"send":    func(d *Daemon) error { _, err := d.send(ctx, st, "oi", "", nil); return err },
		"react":   func(d *Daemon) error { return d.react(ctx, st, "s1", "❤️") },
		"revoke":  func(d *Daemon) error { return d.revoke(ctx, st, "meu") },
		"edit":    func(d *Daemon) error { return d.edit(ctx, st, "meu", "outro") },
		"pin":     func(d *Daemon) error { return d.pin(ctx, st, "s1", 60) },
		"keep":    func(d *Daemon) error { return d.keepInChat(ctx, st, "s1", true) },
		"poll":    func(d *Daemon) error { _, err := d.sendPoll(ctx, st, "?", []string{"a", "b"}, true); return err },
		"evento":  func(d *Daemon) error { _, err := d.sendEvent(ctx, st, "e", 1, "", ""); return err },
		"contato": func(d *Daemon) error { _, err := d.sendContact(ctx, st, anaJID, "Ana"); return err },
		"forward": func(d *Daemon) error { _, err := d.forward(ctx, st, anaJID, "1"); return err },
		"notificação": func(d *Daemon) error {
			d.replyFromNotification(st, "oi")
			return errStatusSend
		},
	}
	for nome, f := range casos {
		d, saiu := daemonQueAnota(t)
		d.onMessage(ctx, statusDe("s1", "oi", time.Now()), true)
		meu := statusDe("meu", "meu", time.Now())
		meu.Info.IsFromMe = true
		d.onMessage(ctx, meu, true)
		if err := f(d); !errors.Is(err, errStatusSend) {
			t.Errorf("%s: %v", nome, err)
		}
		if len(*saiu) != 0 {
			t.Errorf("%s publicou no status: %+v", nome, *saiu)
		}
	}
}

// Responder a um status vai para a pessoa, citando o status.
func TestRespostaAoStatusVaiParaAPessoa(t *testing.T) {
	d, saiu := daemonQueAnota(t)
	d.onMessage(context.Background(), statusDe("s1", "praia", time.Now()), true)
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "que lindo", ReplyTo: "status@broadcast|s1"}); err != nil {
		t.Fatal(err)
	}
	if len(*saiu) != 1 || (*saiu)[0].para.String() != anaJID {
		t.Fatalf("foi para: %+v", *saiu)
	}
	ci := (*saiu)[0].msg.GetExtendedTextMessage().GetContextInfo()
	if ci.GetRemoteJID() != "status@broadcast" || ci.GetStanzaID() != "s1" || ci.GetParticipant() != anaJID {
		t.Fatalf("citação: %+v", ci)
	}
}

// cli.SendMessage só em rawSend; rawSend e publishStatus só em status.go.
func TestSoStatusGoFalaComALista(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "status.go" {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok {
				switch s.Sel.Name {
				case "SendMessage", "rawSend", "publishStatus", "StatusBroadcastJID":
					t.Errorf("%s usa %s: envio fora de status.go passa por d.sendMessage", name, s.Sel.Name)
				}
			}
			return true
		})
	}
}

// opsDoProtocolo lê as constantes Op* do ipc/proto.go.
func opsDoProtocolo(t *testing.T) []string {
	t.Helper()
	tree, err := parser.ParseFile(token.NewFileSet(), "../ipc/proto.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(tree, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok && len(vs.Names) == 1 && strings.HasPrefix(vs.Names[0].Name, "Op") {
			if lit, ok := vs.Values[0].(*ast.BasicLit); ok {
				out = append(out, strings.Trim(lit.Value, `"`))
			}
		}
		return true
	})
	return out
}

func TestStatusNaoApareceNaLista(t *testing.T) {
	d, _ := daemonQueAnota(t)
	cli := ouvirEventos(t, d)
	ctx := context.Background()
	ana, _ := types.ParseJID(anaJID)
	d.onMessage(ctx, statusDe("s1", "praia", time.Now()), true)
	if esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatal("status novo não avisou")
	}
	// Recibos e edições dos status, conversa trancada e conversa vazia: nada
	// disso vira EvChat, mas quem chamou recebe o Chat.
	recibo := func(tipo types.ReceiptType, meu bool, ids ...string) {
		d.onReceipt(ctx, &events.Receipt{MessageIDs: ids, Type: tipo, Timestamp: time.Now(),
			MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: ana, IsFromMe: meu}})
	}
	recibo(types.ReceiptTypeRead, true, "s1")
	d.applyUpdate(statusChat, "s1", "revoked", "", false, true)
	_ = d.st.SetLocked(anaJID, true)
	if c := d.pushChat(anaJID); c.JID != anaJID || c.Kind != "dm" {
		t.Fatalf("quem chamou não recebeu o Chat: %+v", c)
	}
	_ = d.st.UpsertChat("5511900000009@s.whatsapp.net", "Vazia", false, 0, 0)
	d.pushChat("5511900000009@s.whatsapp.net")
	d.pushChat(statusChat)
	if f := esperarEvento(cli, ipc.EvChat, calma*2); f != nil {
		t.Fatalf("apareceu na lista: %s", f.Data)
	}
	_ = d.st.SetLocked(anaJID, false)
	d.pushChat(anaJID)
	if esperarEvento(cli, ipc.EvChat, time.Second) == nil {
		t.Fatal("a conversa de verdade parou de avisar")
	}
}

func TestVistoEVisualizacoesDoStatus(t *testing.T) {
	d, _ := daemonQueAnota(t)
	cli := ouvirEventos(t, d)
	ctx := context.Background()
	ana, _ := types.ParseJID(anaJID)
	d.onMessage(ctx, statusDe("s1", "um", time.Now()), true)
	d.onMessage(ctx, statusDe("s2", "dois", time.Now()), true)
	meu := statusDe("meu", "meu", time.Now())
	meu.Info.IsFromMe = true
	d.onMessage(ctx, meu, true)
	esperarEvento(cli, ipc.EvStatuses, time.Second)

	situacao := func(id string) int { m, _, _ := d.st.Message(statusChat, id); return m.Status }
	// Visto por aqui (o recibo ao WhatsApp falha sem conexão; grava mesmo assim).
	d.cfg.Privacy.ReadReceipts = false
	if err := d.viewStatus(ctx, anaJID, []string{"s1"}); err != nil || situacao("s1") != 3 {
		t.Fatalf("visto não gravou: %v %d", err, situacao("s1"))
	}
	if esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatal("visto não avisou")
	}
	// Visto no celular.
	d.onReceipt(ctx, &events.Receipt{MessageIDs: []string{"s2"}, Type: types.ReceiptTypeReadSelf, Timestamp: time.Now(),
		MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: ana, IsFromMe: true}})
	if situacao("s2") != 3 || esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatalf("visto no celular: %d", situacao("s2"))
	}
	// Alguém viu o seu.
	d.onReceipt(ctx, &events.Receipt{MessageIDs: []string{"meu"}, Type: types.ReceiptTypeRead, Timestamp: time.Now(),
		MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: ana}})
	if esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatal("visualização não avisou")
	}
	info, err := d.msgInfo(ctx, statusChat, "meu")
	if err != nil || len(info.Read) != 1 {
		t.Fatalf("quem viu: %+v %v", info, err)
	}
	// Apagado por quem postou.
	rev := statusDe("rev", "", time.Now())
	rev.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		Key: d.cli.BuildMessageKey(types.StatusBroadcastJID, ana, "s1")}}
	d.onMessage(ctx, rev, true)
	if esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatal("apagado não avisou")
	}
	if list, _ := d.statuses(ctx); len(list) != 2 {
		t.Fatalf("sobraram: %+v", list)
	}
}
