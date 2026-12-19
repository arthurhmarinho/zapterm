package ipc

import (
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TUI parada com a fila cheia: perder evento em silêncio deixaria a tela
// velha para sempre. A conexão fecha (Events termina) e a TUI reconecta.
func TestFilaCheiaFechaAConexao(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "f.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		enc := json.NewEncoder(c)
		for range 1200 {
			if enc.Encode(Frame{Event: EvChat, Data: json.RawMessage("{}")}) != nil {
				return
			}
		}
	}()
	cl, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	select {
	case <-cl.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("a conexão continuou aberta depois de perder eventos")
	}
	n := 0
	for range cl.Events() { // o que coube ainda chega, e a fila termina
		n++
	}
	if n != cap(cl.events) {
		t.Fatalf("eventos entregues: %d", n)
	}
	if err := cl.Call(Request{Op: OpStatus}, nil); err == nil {
		t.Fatal("pedido numa conexão fechada devia falhar")
	}
}
