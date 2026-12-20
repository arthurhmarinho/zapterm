package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

func cliente(t *testing.T, sock string) *Client {
	t.Helper()
	c, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestPedidoRespostaEErro(t *testing.T) {
	_, sock := servidor(t, func(conn uint64, r Request) (any, error) {
		switch r.Op {
		case OpMessages:
			return []Message{{ID: "1", Chat: r.Chat, Text: r.Text, TS: r.Before}}, nil
		case OpSend:
			return nil, errors.New("recusado: " + r.Text)
		case OpStarred:
			return make(chan int), nil // não vira JSON
		case "conn":
			return conn, nil
		}
		return nil, nil
	})
	a, b := cliente(t, sock), cliente(t, sock)
	var msgs []Message
	if err := a.Call(Request{Op: OpMessages, Chat: "c", Text: "olá\nção", Before: 7}, &msgs); err != nil || len(msgs) != 1 ||
		msgs[0].Text != "olá\nção" || msgs[0].TS != 7 {
		t.Fatalf("%+v %v", msgs, err)
	}
	err := a.Call(Request{Op: OpSend, Text: "x"}, nil)
	if err == nil || err.Error() != "recusado: x" || Uncertain(err) {
		t.Fatalf("%v", err)
	}
	if err := a.Call(Request{Op: OpStarred}, nil); err == nil {
		t.Fatal("resposta que não vira JSON devia ser erro")
	}
	var ca, cb uint64
	_ = a.Call(Request{Op: "conn"}, &ca)
	_ = b.Call(Request{Op: "conn"}, &cb)
	if ca == cb || ca == 0 {
		t.Fatalf("conexões %d %d", ca, cb)
	}
	// Vários pedidos ao mesmo tempo: cada um recebe a sua resposta.
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var got []Message
			if err := a.Call(Request{Op: OpMessages, Text: fmt.Sprint(i)}, &got); err != nil || got[0].Text != fmt.Sprint(i) {
				t.Errorf("%d: %+v %v", i, got, err)
			}
		}()
	}
	wg.Wait()
}

func TestJSONInvalidoNaoDerruba(t *testing.T) {
	_, sock := servidor(t, func(uint64, Request) (any, error) { return "ok", nil })
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "isto não é json\n{\"id\":5,\"op\":\"status\",\"campo_novo\":1}\n")
	sc := bufio.NewScanner(c)
	var f Frame
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &f) != nil || !strings.HasPrefix(f.Error, "json inválido") || f.ID != 0 {
		t.Fatalf("%q", sc.Text())
	}
	f = Frame{}
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &f) != nil || f.ID != 5 || string(f.Data) != `"ok"` {
		t.Fatalf("depois do lixo: %q", sc.Text())
	}
}

// Cliente que não lê: é desconectado, sem travar os outros.
func TestClienteLentoSaiSozinho(t *testing.T) {
	fechou := make(chan uint64, 4)
	srv, sock := servidor(t, func(uint64, Request) (any, error) { return nil, nil })
	srv.OnClose = func(id uint64) { fechou <- id }
	lento, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer lento.Close()
	bom := cliente(t, sock)
	var lidos atomic.Int64
	go func() {
		for range bom.Events() {
			lidos.Add(1)
		}
	}()
	ate(t, "não conectaram", func() bool { return srv.Clients() == 2 })
	grande := strings.Repeat("x", 4096)
	for i := range 2000 {
		srv.Broadcast(EvChat, grande)
		ate(t, "o lento travou o bom", func() bool { return lidos.Load() == int64(i+1) })
		if srv.Clients() == 1 {
			break
		}
	}
	select {
	case <-fechou:
	case <-time.After(5 * time.Second):
		t.Fatal("o lento continuou")
	}
	if err := bom.Call(Request{Op: OpStatus}, nil); err != nil || srv.Clients() != 1 {
		t.Fatalf("o bom caiu junto: %v", err)
	}
}

// O daemon cai com um pedido pendente: erro na hora, e em dúvida.
func TestQuedaComPedidoPendente(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "q.sock")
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
		bufio.NewReader(c).ReadString('\n') // recebeu, e morreu
		c.Close()
	}()
	c := cliente(t, sock)
	inicio := time.Now()
	err = c.Call(Request{Op: OpSend, Text: "oi"}, nil)
	if !errors.Is(err, ErrClosed) || !Uncertain(err) || time.Since(inicio) > 3*time.Second {
		t.Fatalf("%v em %v", err, time.Since(inicio))
	}
	if _, ok := <-c.Events(); ok {
		t.Fatal("os eventos continuam abertos")
	}
	if err := c.Call(Request{Op: OpStatus}, nil); !Uncertain(err) {
		t.Fatalf("depois da queda: %v", err)
	}
}

func TestSocketOrfaoEDaemonVivo(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	sock := filepath.Join(t.TempDir(), "o.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close() // morreu e deixou o arquivo
	srv, err := Listen(sock, func(uint64, Request) (any, error) { return nil, nil }, log)
	if err != nil {
		t.Fatalf("socket órfão: %v", err)
	}
	defer srv.Close()
	go srv.Serve()
	if st, err := os.Stat(sock); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	if _, err := Listen(sock, nil, log); err == nil {
		t.Fatal("dois daemons no mesmo socket")
	}
	if pid, err := cliente(t, sock).PeerPID(); err != nil || pid != os.Getpid() {
		t.Fatalf("%d %v", pid, err)
	}
}

func TestIDsDeMensagem(t *testing.T) {
	vistos := map[string]bool{}
	for range 1000 {
		id := NewMsgID()
		if !ValidMsgID(id) || vistos[id] {
			t.Fatal(id)
		}
		vistos[id] = true
	}
	// O prazo da TUI é maior que o do daemon em todo envio.
	for op, daemon := range map[string]time.Duration{OpSend: 25 * time.Second, OpSendPoll: 25 * time.Second, OpSendEvent: 25 * time.Second,
		OpSendContact: 25 * time.Second, OpSendSticker: 2 * time.Minute, OpSendAudio: 3 * time.Minute, OpSendImage: 3 * time.Minute,
		OpSendFile: 10 * time.Minute, OpSendAlbum: 15 * time.Minute, OpForward: 3 * time.Minute} {
		if callTimeout(op) <= daemon {
			t.Errorf("%s: %v", op, callTimeout(op))
		}
	}
}

// Encerrar espera o pedido que está no meio e recusa os novos.
func TestShutdownEsperaOsPedidosEmAndamento(t *testing.T) {
	solta := make(chan struct{})
	comecou := make(chan struct{}, 1)
	srv, sock := servidor(t, func(_ uint64, r Request) (any, error) {
		if r.Op == OpSend {
			comecou <- struct{}{}
			<-solta
		}
		return "ok", nil
	})
	cl, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	envio := make(chan error, 1)
	go func() { envio <- cl.Call(Request{Op: OpSend, Chat: "c", Text: "oi"}, nil) }()
	<-comecou

	acabou := make(chan bool, 1)
	go func() { acabou <- srv.Shutdown(5 * time.Second) }()
	select {
	case <-acabou:
		t.Fatal("o Shutdown não esperou o envio em andamento")
	case <-time.After(100 * time.Millisecond):
	}
	// Pedido novo é recusado, não fica pendurado.
	if err := cl.Call(Request{Op: OpStatus}, nil); err == nil || !strings.Contains(err.Error(), ErrShuttingDown.Error()) {
		t.Fatalf("pedido depois do Shutdown: %v", err)
	}
	close(solta)
	if err := <-envio; err != nil {
		t.Fatalf("o envio em andamento foi cortado: %v", err)
	}
	select {
	case ok := <-acabou:
		if !ok {
			t.Fatal("Shutdown disse que sobrou pedido")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("o Shutdown não terminou depois do envio")
	}
}

// Pedido que não acaba não prende o encerramento além do prazo.
func TestShutdownTemPrazo(t *testing.T) {
	solta := make(chan struct{})
	defer close(solta)
	comecou := make(chan struct{}, 1)
	srv, sock := servidor(t, func(_ uint64, r Request) (any, error) {
		comecou <- struct{}{}
		<-solta
		return nil, nil
	})
	cl, err := Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	go cl.Call(Request{Op: OpSend, Chat: "c"}, nil)
	<-comecou
	inicio := time.Now()
	if srv.Shutdown(100 * time.Millisecond) {
		t.Fatal("devolveu true com pedido pendente")
	}
	if d := time.Since(inicio); d < 100*time.Millisecond || d > time.Second {
		t.Fatalf("esperou %v", d)
	}
}

func TestShutdownSemPedidosVoltaNaHora(t *testing.T) {
	srv, _ := servidor(t, func(uint64, Request) (any, error) { return nil, nil })
	if !srv.Shutdown(time.Minute) {
		t.Fatal("sem pedidos devia voltar true")
	}
}

func TestSocketAlive(t *testing.T) {
	srv, sock := servidor(t, func(uint64, Request) (any, error) { return nil, nil })
	if !srv.SocketAlive() {
		t.Fatal("deveria estar vivo logo após Listen")
	}
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	if srv.SocketAlive() {
		t.Fatal("deveria retornar false após os.Remove")
	}
	// Substituir por outro arquivo/inode no mesmo caminho também deve retornar false.
	if err := os.WriteFile(sock, []byte("outro"), 0o600); err != nil {
		t.Fatal(err)
	}
	if srv.SocketAlive() {
		t.Fatal("deveria retornar false após substituição por outro inode")
	}
}
