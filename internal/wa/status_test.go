package wa

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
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
		for i, chat := range []string{"status@broadcast", "status:3@broadcast", " status@broadcast "} {
			// Subteste: cada daemon fecha antes do próximo. O nome entra no caminho do
			// banco e do socket: sem "#" (fragmento da URI do SQLite) e curto (limite do
			// caminho do socket).
			t.Run(fmt.Sprintf("%s_%d", op, i), func(t *testing.T) {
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
			})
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

func subidaFalsa(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	return whatsmeow.UploadResponse{URL: "https://x", DirectPath: "/x", MediaKey: make([]byte, 32)}, nil
}

func TestPublicarStatus(t *testing.T) {
	d, saiu := daemonQueAnota(t)
	d.uploadFn = subidaFalsa
	cli := ouvirEventos(t, d)
	dir := t.TempDir()
	foto := filepath.Join(dir, "praia.png")
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 20, 10)))
	_ = os.WriteFile(foto, buf.Bytes(), 0o600)
	video := filepath.Join(dir, "v.mp4")
	_ = os.WriteFile(video, []byte("mp4"), 0o600)
	doc := filepath.Join(dir, "a.pdf")
	_ = os.WriteFile(doc, []byte("%PDF"), 0o600)

	n := 0
	base := time.Now()
	publicar := func(text, path string) (*waE2E.Message, error) {
		n++
		id := fmt.Sprint("p", n)
		d.sendFn = func(_ context.Context, jid types.JID, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
			*saiu = append(*saiu, envio{jid, msg})
			return whatsmeow.SendResponse{ID: id, Timestamp: base.Add(time.Duration(n) * time.Second)}, nil
		}
		antes := len(*saiu)
		_, err := d.handle(1, ipc.Request{Op: ipc.OpPostStatus, Text: text, Path: path})
		if len(*saiu) == antes {
			return nil, err
		}
		return (*saiu)[antes].msg, err
	}
	if msg, err := publicar("  oi  ", ""); err != nil || msg.GetExtendedTextMessage().GetText() != "oi" {
		t.Fatalf("texto: %+v %v", msg, err)
	}
	if msg, err := publicar("sol", foto); err != nil || msg.GetImageMessage().GetCaption() != "sol" {
		t.Fatalf("foto: %+v %v", msg, err)
	}
	if msg, err := publicar("", video); err != nil || msg.GetVideoMessage().GetMimetype() != "video/mp4" {
		t.Fatalf("vídeo: %+v %v", msg, err)
	}
	for _, ruim := range []string{doc, filepath.Join(dir, "nao-existe.png"), filepath.Join(dir, "nao-existe.mp4")} {
		if msg, err := publicar("x", ruim); err == nil || msg != nil {
			t.Fatalf("%s: %v", ruim, err)
		}
	}
	if msg, err := publicar("   ", ""); err == nil || msg != nil {
		t.Fatal("publicou vazio")
	}
	for _, e := range *saiu {
		if e.para != types.StatusBroadcastJID {
			t.Fatalf("foi para %s", e.para)
		}
	}
	if esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatal("publicar não avisou")
	}
	list, _ := d.statuses(context.Background())
	if len(list) != 3 || list[0].BgArgb != 0xFF128C7E || list[0].TextArgb != 0xFFFFFFFF ||
		list[1].Text != "[imagem] sol" || list[1].Media == nil || list[2].Kind != "video" {
		t.Fatalf("lista: %+v", list)
	}
	if _, err := d.st.Chat(statusChat); err == nil {
		t.Fatal("publicar criou uma conversa")
	}

	// Apagar: só o seu, com a revogação indo para a lista.
	*saiu = nil
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpDelStatus, Msg: "p1"}); err != nil {
		t.Fatal(err)
	}
	pm := (*saiu)[0].msg.GetProtocolMessage()
	if (*saiu)[0].para != types.StatusBroadcastJID || pm.GetType() != waE2E.ProtocolMessage_REVOKE || pm.GetKey().GetID() != "p1" {
		t.Fatalf("revogação: %+v", (*saiu)[0])
	}
	if list, _ := d.statuses(context.Background()); len(list) != 2 {
		t.Fatalf("continua na lista: %+v", list)
	}
	d.onMessage(context.Background(), statusDe("dela", "oi", time.Now()), true)
	*saiu = nil
	for _, id := range []string{"dela", "nao-existe"} {
		if _, err := d.handle(1, ipc.Request{Op: ipc.OpDelStatus, Msg: id}); err == nil || len(*saiu) != 0 {
			t.Fatalf("apagou %s: %v", id, err)
		}
	}
}

func TestQuemVeOStatus(t *testing.T) {
	d, _ := daemonQueAnota(t)
	ctx := context.Background()
	var jids []types.JID
	for i := range 4 {
		j := types.NewJID(fmt.Sprint("551190000000", i), types.DefaultUserServer)
		jids = append(jids, j)
		nome := "Contato"
		if i == 3 {
			nome = "" // só nome de perfil: não está na agenda
			_, _, _ = d.cli.Store.Contacts.PutPushName(ctx, j, "Perfil")
			continue
		}
		if err := d.cli.Store.Contacts.PutContactName(ctx, j, nome, nome); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		p    types.StatusPrivacy
		want ipc.Audience
	}{
		{types.StatusPrivacy{Type: types.StatusPrivacyTypeContacts}, ipc.Audience{Kind: "contacts", Count: 3}},
		{types.StatusPrivacy{Type: types.StatusPrivacyTypeBlacklist, List: jids[:1]}, ipc.Audience{Kind: "blacklist", Count: 2, Excluded: 1}},
		{types.StatusPrivacy{Type: types.StatusPrivacyTypeWhitelist, List: jids[:2]}, ipc.Audience{Kind: "whitelist", Count: 2}},
	} {
		d.audienceFn = func(context.Context) ([]types.StatusPrivacy, error) { return []types.StatusPrivacy{c.p}, nil }
		got, err := d.audience(ctx)
		if err != nil || *got != c.want {
			t.Errorf("%s: %+v %v", c.p.Type, got, err)
		}
	}
	// Sem resposta, erro: a TUI não chega a oferecer publicar.
	d.audienceFn = func(context.Context) ([]types.StatusPrivacy, error) { return nil, nil }
	if _, err := d.audience(ctx); err == nil {
		t.Fatal("audiência desconhecida virou resposta")
	}
}

func TestStatusSilenciadoPersiste(t *testing.T) {
	d, _ := daemonQueAnota(t)
	cli := ouvirEventos(t, d)
	ctx := context.Background()
	ana, _ := types.ParseJID(anaJID)
	lid := types.NewJID("100000000000001", types.HiddenUserServer)
	d.onMessage(ctx, statusDe("s1", "oi", time.Now()), true)
	esperarEvento(cli, ipc.EvStatuses, time.Second)
	mudo := func(on bool) {
		d.onEvent(&events.UserStatusMute{JID: lid, Action: &waSyncAction.UserStatusMuteAction{Muted: proto.Bool(on)}})
	}
	silenciado := func() bool { l, _ := d.statuses(ctx); return len(l) == 1 && l[0].StatusMuted }
	// O silenciar chega pelo LID antes de o número dele ser conhecido.
	mudo(true)
	if esperarEvento(cli, ipc.EvStatuses, time.Second) == nil {
		t.Fatal("silenciar não avisou")
	}
	if silenciado() {
		t.Fatal("sem o mapa não dá para saber")
	}
	if err := d.cli.Store.LIDs.PutLIDMapping(ctx, lid, ana); err != nil {
		t.Fatal(err)
	}
	if !silenciado() {
		t.Fatal("silenciado pelo LID não valeu para o número")
	}
	mudo(true)
	mudo(false)
	if silenciado() {
		t.Fatal("voltar a ver não valeu")
	}
}
