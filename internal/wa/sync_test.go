package wa

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/store"
)

func novoDaemonSync(t *testing.T) (*Daemon, *ipc.Client) {
	t.Helper()
	d, _ := daemonPareado(t)
	sock := filepath.Join(t.TempDir(), "s.sock")
	srv, err := ipc.Listen(sock, d.handle, d.log)
	if err != nil {
		t.Fatal(err)
	}
	d.srv = srv
	go srv.Serve()
	t.Cleanup(func() {
		d.clearSyncState()
		d.stopConnecting()
		srv.Close()
	})
	cl, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return d, cl
}

func TestOfflineSyncSuppressesIndividualBroadcasts(t *testing.T) {
	d, cl := novoDaemonSync(t)
	chat := types.NewJID("5511999990001", types.DefaultUserServer)

	d.onEvent(&events.OfflineSyncPreview{Total: 3})

	msg := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat},
			ID:            "off-1",
			Timestamp:     time.Now(),
		},
		Message: &waE2E.Message{Conversation: proto.String("oi offline")},
	}
	if !d.onEventAck(msg) {
		t.Fatal("onEventAck devia retornar true durante sync offline")
	}

	d.onEvent(&events.Receipt{
		MessageSource: types.MessageSource{Chat: chat, Sender: chat},
		MessageIDs:    []string{"off-1"},
		Timestamp:     time.Now(),
		Type:          types.ReceiptTypeDelivered,
	})

	// Mensagem deve estar gravada no SQLite.
	if _, _, err := d.st.Message(chat.String(), "off-1"); err != nil {
		t.Fatalf("mensagem offline não gravada: %v", err)
	}

	d.onEvent(&events.OfflineSyncCompleted{Count: 2})

	reloads := 0
	deadline := time.After(time.Second)
loop:
	for {
		select {
		case f := <-cl.Events():
			switch f.Event {
			case ipc.EvMessage, ipc.EvChat, ipc.EvUpdate:
				t.Fatalf("evento individual inesperado durante sync offline: %s", f.Event)
			case ipc.EvReload:
				reloads++
				if reloads == 1 {
					break loop
				}
			}
		case <-deadline:
			t.Fatalf("não recebeu EvReload; reloads=%d", reloads)
		}
	}
	if d.inOfflineBulk() {
		t.Fatal("sync offline ainda ativo após OfflineSyncCompleted")
	}
}

func TestOfflineSyncClearedOnDisconnect(t *testing.T) {
	d, _ := novoDaemonSync(t)
	d.onEvent(&events.OfflineSyncPreview{Total: 10})
	if !d.inOfflineBulk() {
		t.Fatal("esperava sync offline ativo")
	}
	d.onEvent(&events.Disconnected{})
	if d.inOfflineBulk() {
		t.Fatal("sync offline devia ter sido limpo em Disconnected")
	}
}

func BenchmarkOnHistory(b *testing.B) {
	dir := b.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	container, err := sqlstore.New(context.Background(), "sqlite",
		"file:"+filepath.Join(dir, "session.db")+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", waLogger{log})
	if err != nil {
		b.Fatal(err)
	}
	defer container.Close()
	dev := container.NewDevice()
	me := types.NewADJID("5511900000000", 0, 1)
	dev.ID = &me
	dev.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := dev.Save(context.Background()); err != nil {
		b.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "messages.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	sock := filepath.Join(dir, "b.sock")
	d := &Daemon{log: log, st: st, cli: whatsmeow.NewClient(dev, waLogger{log}), notif: newNotifier()}
	srv, err := ipc.Listen(sock, d.handle, log)
	if err != nil {
		b.Fatal(err)
	}
	d.srv = srv
	defer srv.Close()

	const chatJID = "5511999998888@s.whatsapp.net"
	const nMsgs = 500
	hms := make([]*waHistorySync.HistorySyncMsg, nMsgs)
	now := uint64(time.Now().Unix())
	for i := range nMsgs {
		id := fmt.Sprintf("h-%d", i)
		hms[i] = &waHistorySync.HistorySyncMsg{
			Message: &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{
					RemoteJID: proto.String(chatJID),
					FromMe:    proto.Bool(i%2 == 0),
					ID:        proto.String(id),
				},
				MessageTimestamp: proto.Uint64(now - uint64(i)),
				Message:          &waE2E.Message{Conversation: proto.String("mensagem de teste")},
			},
		}
	}
	evt := &events.HistorySync{
		Data: &waHistorySync.HistorySync{
			SyncType: waHistorySync.HistorySync_RECENT.Enum(),
			Progress: proto.Uint32(100),
			Conversations: []*waHistorySync.Conversation{{
				ID:                    proto.String(chatJID),
				Name:                  proto.String("Bench"),
				ConversationTimestamp: proto.Uint64(now),
				Messages:              hms,
			}},
		},
	}

	b.ResetTimer()
	for range b.N {
		d.onHistory(context.Background(), evt)
	}
}
