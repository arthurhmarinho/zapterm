package ipc

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func TestBurstWithoutDisconnect(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "burst.sock")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := Listen(sock, func(uint64, Request) (any, error) { return "ok", nil }, log)
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	cl, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	// Aguarda registro do cliente no servidor.
	var res string
	if err := cl.Call(Request{Op: OpStatus}, &res); err != nil {
		t.Fatal(err)
	}

	const total = 600
	for i := range total {
		srv.Broadcast(EvChat, Chat{JID: "1@s.whatsapp.net", LastTS: int64(i)})
	}

	deadline := time.After(3 * time.Second)
	got := 0
	for got < total {
		select {
		case _, ok := <-cl.Events():
			if !ok {
				t.Fatalf("cliente desconectado após %d/%d eventos", got, total)
			}
			got++
		case <-deadline:
			t.Fatalf("timeout esperando eventos: %d/%d", got, total)
		}
	}
}
