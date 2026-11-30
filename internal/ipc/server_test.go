package ipc

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

func servidor(t *testing.T, h Handler) (*Server, string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "s.sock")
	srv, err := Listen(sock, h, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	return srv, sock
}

func ate(t *testing.T, o string, cond func() bool) {
	t.Helper()
	fim := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(fim) {
			t.Fatal(o)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Envio lento: 50 textos de uma conversa saem na ordem do socket, sem
// segurar outra conversa, um upload nem as demais operações.
func TestTextosNaOrdemDoSocket(t *testing.T) {
	var mu sync.Mutex
	ordem := map[string][]string{}
	solta := make(chan struct{})
	srv, sock := servidor(t, func(_ uint64, r Request) (any, error) {
		switch {
		case r.Op == OpSendFile:
			<-solta
		case r.Op == OpSend && r.Chat == "lenta":
			<-solta
		case r.Op == OpSend:
			time.Sleep(time.Duration(len(r.Text)%3) * time.Millisecond)
		}
		mu.Lock()
		ordem[r.Op+r.Chat] = append(ordem[r.Op+r.Chat], r.Text)
		mu.Unlock()
		return nil, nil
	})
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	enc := json.NewEncoder(c)
	go io.Copy(io.Discard, c)
	_ = enc.Encode(Request{ID: 1, Op: OpSendFile, Chat: "a", Text: "upload"})
	_ = enc.Encode(Request{ID: 2, Op: OpSend, Chat: "lenta", Text: "x"})
	var quer []string
	for i := range 50 {
		s := fmt.Sprintf("%*d", i%5+1, i)
		quer = append(quer, s)
		_ = enc.Encode(Request{ID: int64(10 + i), Op: OpSend, Chat: "a", Text: s})
	}
	_ = enc.Encode(Request{ID: 99, Op: OpStatus})
	pronto := func(k string, n int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return len(ordem[k]) == n }
	}
	ate(t, "as outras operações esperaram", pronto(OpStatus, 1))
	ate(t, "os textos não saíram", pronto(OpSend+"a", 50))
	if !slices.Equal(ordem[OpSend+"a"], quer) {
		t.Fatalf("fora de ordem: %v", ordem[OpSend+"a"])
	}
	close(solta)
	ate(t, "a fila da conversa ficou", func() bool { srv.qmu.Lock(); defer srv.qmu.Unlock(); return len(srv.queues) == 0 })
}

// Fechar a TUI não cancela o que foi aceito nem deixa goroutine para trás.
func TestFecharNaoCancelaOAceito(t *testing.T) {
	antes := runtime.NumGoroutine()
	var mu sync.Mutex
	var feitos []string
	srv, sock := servidor(t, func(_ uint64, r Request) (any, error) {
		if r.Op == OpSend {
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			feitos = append(feitos, r.Text)
			mu.Unlock()
		}
		return nil, nil
	})
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(c)
	for i := range 20 {
		_ = enc.Encode(Request{ID: int64(i + 1), Op: OpSend, Chat: "a", Text: fmt.Sprint(i)})
	}
	ate(t, "nada chegou", func() bool { mu.Lock(); defer mu.Unlock(); return len(feitos) > 0 })
	c.Close()
	ate(t, "o aceito foi cancelado", func() bool { mu.Lock(); defer mu.Unlock(); return len(feitos) == 20 })
	srv.Close()
	ate(t, "sobrou goroutine", func() bool { return runtime.NumGoroutine() <= antes })
}
