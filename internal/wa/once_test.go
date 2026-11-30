package wa

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
)

// daemonIdempotente manda de mentira respeitando o ID pedido.
func daemonIdempotente(t *testing.T) (*Daemon, func() []string) {
	t.Helper()
	d, _ := daemonQueAnota(t)
	var mu sync.Mutex
	var ids []string
	d.sendFn = func(ctx context.Context, _ types.JID, _ *waE2E.Message) (whatsmeow.SendResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		id := msgIDOf(ctx)
		ids = append(ids, id)
		if id == "" {
			id = "sorteado"
		}
		return whatsmeow.SendResponse{ID: id, Timestamp: time.Now()}, nil
	}
	d.uploadFn = func(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
		return whatsmeow.UploadResponse{}, nil
	}
	return d, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(ids) }
}

func foto(t *testing.T, nome string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), nome)
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 20, 10)))
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMesmoIDNaoMandaDuasVezes(t *testing.T) {
	f := foto(t, "a.png")
	doc := filepath.Join(t.TempDir(), "a.bin")
	_ = os.WriteFile(doc, []byte("x"), 0o600)
	for nome, req := range map[string]ipc.Request{
		"texto":   {Op: ipc.OpSend, Text: "oi"},
		"arquivo": {Op: ipc.OpSendFile, Path: f},
		"imagem":  {Op: ipc.OpSendImage, Path: f},
		"contato": {Op: ipc.OpSendContact, Msg: bia.String(), Text: "Bia"},
		"enquete": {Op: ipc.OpSendPoll, Text: "?", Options: []string{"a", "b"}},
		"evento":  {Op: ipc.OpSendEvent, Text: "festa", Before: time.Now().UnixMilli()},
		"áudio":   {Op: ipc.OpSendAudio, Path: doc, Seconds: 1},
		"doc":     {Op: ipc.OpSendFile, Path: doc},

		"figurinha": {Op: ipc.OpSendSticker, SrcChat: anaJID, Msg: "fig"},
	} {
		d, ids := daemonIdempotente(t)
		d.onMessage(context.Background(), evento("fig", de(ana, ana), time.Now(), &waE2E.Message{StickerMessage: &waE2E.StickerMessage{}}), false)
		base, _ := mediaBase("fig")
		_ = os.WriteFile(base+".webp", []byte("x"), 0o600)
		req.Chat, req.MsgID = anaJID, ipc.NewMsgID()
		for i := range 2 {
			res, err := d.handle(1, req)
			if err != nil {
				t.Fatalf("%s: %v", nome, err)
			}
			if m, ok := res.(ipc.Message); !ok || m.ID != req.MsgID || !m.FromMe {
				t.Fatalf("%s (%d): %+v", nome, i, res)
			}
		}
		if got := ids(); len(got) != 1 || got[0] != req.MsgID {
			t.Errorf("%s: saiu %v", nome, got)
		}
		if got, err := d.handle(1, ipc.Request{Op: ipc.OpSentCheck, Chat: anaJID, Options: []string{req.MsgID, ipc.NewMsgID()}}); err != nil ||
			!slices.Equal(got.([]string), []string{req.MsgID}) {
			t.Errorf("%s: conferência %v %v", nome, got, err)
		}
	}
	// Sem ID: como antes.
	d, ids := daemonIdempotente(t)
	for range 2 {
		if _, err := d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "oi"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := ids(); len(got) != 2 || got[0] != "" {
		t.Fatalf("%v", got)
	}
}

func TestIDInvalidoOuAlheio(t *testing.T) {
	d, ids := daemonIdempotente(t)
	alheio := ipc.NewMsgID()
	d.st.SaveMessage(ipc.Message{ID: alheio, Chat: anaJID, Sender: anaJID, TS: 1, Kind: "text", Text: "x"}, nil, false, false)
	for _, id := range []string{"x", "3EB0", strings.ToLower(ipc.NewMsgID()), ipc.NewMsgID() + "0", "../" + ipc.NewMsgID(), alheio} {
		if _, err := d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "oi", MsgID: id}); !errors.Is(err, errBadMsgID) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if len(ids()) != 0 {
		t.Fatalf("saiu %v", ids())
	}
}

func TestMesmoIDEmVooEsperaOMesmoResultado(t *testing.T) {
	d, _ := daemonIdempotente(t)
	for _, falha := range []error{nil, errors.New("recusado")} {
		solta := make(chan struct{})
		var n atomic.Int32
		d.sendFn = func(ctx context.Context, _ types.JID, _ *waE2E.Message) (whatsmeow.SendResponse, error) {
			n.Add(1)
			<-solta
			return whatsmeow.SendResponse{ID: msgIDOf(ctx), Timestamp: time.Now()}, falha
		}
		id := ipc.NewMsgID()
		var wg sync.WaitGroup
		var erros [4]error
		for i := range erros {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, erros[i] = d.handle(1, ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "oi", MsgID: id})
			}()
		}
		time.Sleep(50 * time.Millisecond)
		close(solta)
		wg.Wait()
		for _, e := range erros {
			if (e == nil) != (falha == nil) {
				t.Fatalf("%v", erros)
			}
		}
		if n.Load() != 1 {
			t.Fatalf("saiu %d vezes", n.Load())
		}
	}
}

// Falhou: o mesmo ID pode ir de novo. Demorou: o erro diz que há dúvida.
func TestFalhaLiberaOID(t *testing.T) {
	d, _ := daemonIdempotente(t)
	boa := d.sendFn
	id := ipc.NewMsgID()
	req := ipc.Request{Op: ipc.OpSend, Chat: anaJID, Text: "oi", MsgID: id}
	for _, c := range []struct {
		err    error
		duvida bool
	}{{errors.New("recusado"), false}, {whatsmeow.ErrNotConnected, false}, {context.DeadlineExceeded, true},
		{whatsmeow.ErrMessageTimedOut, true}, {&whatsmeow.DisconnectedError{Action: "message send"}, true}} {
		d.sendFn = func(context.Context, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error) {
			return whatsmeow.SendResponse{}, c.err
		}
		if _, err := d.handle(1, req); err == nil || ipc.Uncertain(errors.New(err.Error())) != c.duvida {
			t.Errorf("%v: %v", c.err, err)
		}
	}
	d.sendFn = boa
	if _, err := d.handle(1, req); err != nil {
		t.Fatal(err)
	}
}

// Falha no 2º de 3: a nova tentativa não repete o que foi nem o cabeçalho.
func TestAlbumTentaDeNovoSoOQueFalta(t *testing.T) {
	d, _ := daemonIdempotente(t)
	paths := []string{foto(t, "1.png"), foto(t, "2.png"), foto(t, "3.png")}
	ids := []string{ipc.NewMsgID(), ipc.NewMsgID(), ipc.NewMsgID()}
	header := ipc.NewMsgID()
	var saiu []string
	falha := ids[1]
	d.sendFn = func(ctx context.Context, _ types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error) {
		id := msgIDOf(ctx)
		if id == falha {
			return whatsmeow.SendResponse{}, whatsmeow.ErrMessageTimedOut
		}
		if k := m.GetMessageContextInfo().GetMessageAssociation().GetParentMessageKey(); k != nil && k.GetID() != header {
			t.Errorf("item ligado a %q", k.GetID())
		}
		saiu = append(saiu, id)
		return whatsmeow.SendResponse{ID: id, Timestamp: time.Now()}, nil
	}
	req := ipc.Request{Op: ipc.OpSendAlbum, Chat: anaJID, Paths: paths, MsgID: header, MsgIDs: ids, Text: "legenda"}
	_, err := d.handle(1, req)
	if err == nil || !ipc.Uncertain(errors.New(err.Error())) {
		t.Fatalf("%v", err)
	}
	if !slices.Equal(saiu, []string{header, ids[0]}) {
		t.Fatalf("%v", saiu)
	}
	saiu, falha = nil, ""
	os.Remove(paths[0]) // o que já foi pode ter sumido
	if _, err := d.handle(1, req); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saiu, ids[1:]) {
		t.Fatalf("repetiu: %v", saiu)
	}
	// IDs que não batem com os arquivos.
	for _, r := range []ipc.Request{{MsgID: header, MsgIDs: ids[:2]}, {MsgIDs: ids}, {MsgID: header, MsgIDs: []string{ids[0], ids[0], ids[1]}}, {MsgID: header}} {
		r.Op, r.Chat, r.Paths = ipc.OpSendAlbum, anaJID, paths
		if _, err := d.handle(1, r); err == nil {
			t.Errorf("%v passou", r)
		}
	}
}

func TestRespostaPelaNotificacaoQueFalha(t *testing.T) {
	for _, duvida := range []bool{false, true} {
		d, _ := daemonComGrupo(t)
		cli := ouvirEventos(t, d)
		falha := errors.New("sem rede")
		if duvida {
			falha = whatsmeow.ErrMessageTimedOut
		}
		d.sendFn = func(context.Context, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error) {
			return whatsmeow.SendResponse{}, falha
		}
		vistas := notificacoes(d)
		d.replyFromNotification(anaJID, "chego às 8")
		if got := vistas(); len(got) != 1 || !strings.Contains(got[0], "chego às 8") || !strings.Contains(got[0], "Ana") {
			t.Fatalf("%q", got)
		}
		if esperarEvento(cli, ipc.EvOutbox, time.Second) == nil {
			t.Fatal("a TUI não soube")
		}
		items, err := outbox.Load("5511900000000")
		if err != nil || len(items) != 1 || items[0].Text != "chego às 8" || items[0].Req.Chat != anaJID ||
			!ipc.ValidMsgID(items[0].Req.MsgID) || (items[0].State == outbox.Unknown) != duvida {
			t.Fatalf("%+v %v", items, err)
		}
		// Desconectar a conta apaga.
		d.stop = func() {}
		d.setStatus("online")
		d.forgetDrafts()
		if items, _ := outbox.Load("5511900000000"); len(items) != 0 {
			t.Fatalf("ficou: %+v", items)
		}
	}
}
