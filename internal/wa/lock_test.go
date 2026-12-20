package wa

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

func TestLockDoDaemon(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a, err := lockDaemon()
	if err != nil {
		t.Fatal(err)
	}
	lockPath, err := paths.Lock()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != fmt.Sprint(os.Getpid()) {
		t.Fatalf("PID gravado = %q, esperado %d", string(raw), os.Getpid())
	}
	if _, err := lockDaemon(); err == nil || !strings.Contains(err.Error(), "já está rodando") {
		t.Fatalf("o segundo daemon deveria falhar: %v", err)
	}
	a.Close() // o sistema solta o lock quando o arquivo fecha (ou o processo morre)
	b, err := lockDaemon()
	if err != nil {
		t.Fatalf("depois de soltar, o lock deveria voltar: %v", err)
	}
	b.Close()
}

func TestWatchSocketEncerraQuandoSocketSumir(t *testing.T) {
	orig := socketWatchInterval
	socketWatchInterval = 20 * time.Millisecond
	t.Cleanup(func() { socketWatchInterval = orig })

	sock := filepath.Join(t.TempDir(), "watch.sock")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := ipc.Listen(sock, func(uint64, ipc.Request) (any, error) { return nil, nil }, log)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &Daemon{log: log, srv: srv, stop: cancel}
	done := make(chan struct{})
	go func() {
		d.watchSocket(ctx)
		close(done)
	}()

	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchSocket não encerrou após remover o socket")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("d.stop() não cancelou o contexto")
	}
}

// Hello e shutdown valem também sem sessão (pareamento), antes de qualquer
// outra checagem.
func TestHelloEShutdownSemSessao(t *testing.T) {
	d := daemonSemSessao(t)
	if d.paired() {
		t.Fatal("o teste precisa de um daemon sem sessão")
	}
	got, err := d.handle(1, ipc.Request{Op: ipc.OpHello})
	h, _ := got.(ipc.Hello)
	if err != nil || h.Proto != ipc.ProtoVersion || h.Version == "" || h.PID != os.Getpid() {
		t.Fatalf("hello: %+v %v", got, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	d.stop = cancel
	if _, err := d.handle(1, ipc.Request{Op: ipc.OpShutdown}); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(exitDelay + 2*time.Second):
		t.Fatal("o shutdown não encerrou o Run")
	}
}
