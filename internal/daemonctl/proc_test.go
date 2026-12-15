package daemonctl

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/buildinfo"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// O próprio binário de teste faz de daemon quando chamado com "daemon" (é como
// Start o chama): nada do zapterm de verdade roda aqui.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		daemonDeTeste(os.Getenv("ZAPTERM_TEST_DAEMON"))
		return
	}
	dir, err := os.MkdirTemp("", "zapterm-test-ctl")
	if err != nil {
		panic(err)
	}
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		os.Setenv(v, dir)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// daemonDeTeste: "novo" responde como a versão atual, "antigo" não conhece
// hello nem shutdown, "outra" é de outra versão, "morre" sai na hora,
// "lento" é de outra versão e demora a soltar a trava depois de fechar o
// socket, "sem-socket" segura o lock com PID mas fica sem socket no disco,
// e "sem-socket-sai" segura o lock brevemente e sai sem abrir socket.
func daemonDeTeste(modo string) {
	if modo == "morre" {
		os.Exit(3)
	}
	if path, err := paths.Lock(); err == nil {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			os.Exit(5) // "o daemon já está rodando"
		}
		_ = f.Truncate(0)
		_, _ = f.Seek(0, 0)
		_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
		_ = f.Sync()
		defer runtime.KeepAlive(f)
	}
	fim := make(chan os.Signal, 1)
	signal.Notify(fim, syscall.SIGTERM)
	if modo == "sem-socket" {
		select {
		case <-fim:
		case <-time.After(20 * time.Second):
		}
		return
	}
	if modo == "sem-socket-sai" {
		time.Sleep(250 * time.Millisecond)
		return
	}
	versao := buildinfo.V()
	if modo == "outra" || modo == "lento" {
		versao = "v0.0.1"
	}
	srv, err := ipc.Listen(paths.Socket(), func(_ uint64, r ipc.Request) (any, error) {
		switch {
		case modo == "antigo":
			return nil, fmt.Errorf("operação desconhecida: %q", r.Op)
		case r.Op == ipc.OpHello:
			return ipc.Hello{Version: versao, Proto: ipc.ProtoVersion, PID: os.Getpid()}, nil
		case r.Op == ipc.OpShutdown:
			time.AfterFunc(50*time.Millisecond, func() { fim <- syscall.SIGTERM })
		}
		return nil, nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		os.Exit(4)
	}
	go srv.Serve()
	select {
	case <-fim:
	case <-time.After(20 * time.Second): // nunca sobra
	}
	srv.Close()
	if modo == "lento" {
		time.Sleep(1500 * time.Millisecond) // fechando um banco grande
	}
}

func preparar(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "z.sock")
	t.Setenv("ZAPTERM_SOCKET", sock)
	t.Setenv("ZAPTERM_TEST_DAEMON", "novo") // o que Start sobe
	t.Cleanup(func() { _ = Stop() })
	return sock
}

// subir põe no ar um daemon do modo dado, em outro processo.
func subir(t *testing.T, modo string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "daemon")
	cmd.Env = append(os.Environ(), "ZAPTERM_TEST_DAEMON="+modo)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	saiu := make(chan struct{})
	go func() { cmd.Wait(); close(saiu) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-saiu })
	for range 100 {
		if c, err := ipc.Dial(paths.Socket()); err == nil {
			c.Close()
			return cmd
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("o daemon de teste não subiu")
	return nil
}

func pid(t *testing.T, c *ipc.Client) int {
	t.Helper()
	p, err := c.PeerPID()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConnectUsaTrocaOuSobe(t *testing.T) {
	for modo, mesmo := range map[string]bool{"novo": true, "outra": false, "antigo": false} {
		t.Run(modo, func(t *testing.T) {
			preparar(t)
			velho := subir(t, modo)
			c, stale, err := Connect()
			if err != nil || stale {
				t.Fatalf("%v %v", stale, err)
			}
			defer c.Close()
			if got := pid(t, c) == velho.Process.Pid; got != mesmo {
				t.Fatalf("mesmo daemon: %v", got)
			}
			if h, err := c.Hello(); err != nil || h.Version != buildinfo.V() {
				t.Fatalf("%+v %v", h, err)
			}
		})
	}
	t.Run("nenhum", func(t *testing.T) {
		preparar(t)
		c, _, err := Connect()
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	})
	t.Run("socket órfão", func(t *testing.T) {
		sock := preparar(t)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		ln.(*net.UnixListener).SetUnlinkOnClose(false)
		ln.Close()
		c, _, err := Connect()
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	})
}

// O daemon fecha o socket antes de soltar a trava (ainda fecha o banco).
// Subir outro nesse intervalo o faz sair na hora, e ninguém mais sobe.
func TestTrocaEsperaATravaDoVelho(t *testing.T) {
	for name, troca := range map[string]func() (*ipc.Client, error){
		"restart": func() (*ipc.Client, error) {
			if err := Stop(); err != nil {
				return nil, err
			}
			return Start()
		},
		"TUI de outra versão": func() (*ipc.Client, error) {
			c, _, err := Connect()
			return c, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			preparar(t)
			velho := subir(t, "lento")
			c, err := troca()
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if pid(t, c) == velho.Process.Pid {
				t.Fatal("continua o daemon velho")
			}
		})
	}
}

func TestDaemonQueSaiLogo(t *testing.T) {
	preparar(t)
	t.Setenv("ZAPTERM_TEST_DAEMON", "morre")
	inicio := time.Now()
	_, _, err := Connect()
	if err == nil || !strings.Contains(err.Error(), "saiu logo ao subir") || time.Since(inicio) > 5*time.Second {
		t.Fatalf("%v", err)
	}
}

func TestParar(t *testing.T) {
	preparar(t)
	if err := Stop(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("%v", err)
	}
	for _, modo := range []string{"novo", "outra", "antigo"} {
		subir(t, modo)
		if err := Stop(); err != nil {
			t.Fatalf("%s: %v", modo, err)
		}
		if _, err := ipc.Dial(paths.Socket()); err == nil {
			t.Fatalf("%s continua no ar", modo)
		}
	}
}

// Quem atende é este processo: nunca manda sinal a si mesmo.
func TestNaoMataASiMesmo(t *testing.T) {
	sock := preparar(t)
	srv, err := ipc.Listen(sock, func(uint64, ipc.Request) (any, error) { return nil, errors.New("operação desconhecida") },
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve()
	c, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := Reconcile(c); got != Keep {
		t.Fatalf("%d", got)
	}
}

func TestTrava(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if lockHeld() {
		t.Fatal("sem arquivo")
	}
	p, _ := paths.Lock()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if lockHeld() {
		t.Fatal("arquivo solto")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if !lockHeld() {
		t.Fatal("travado e não viu")
	}
}

func TestStopDaemonSemSocket(t *testing.T) {
	preparar(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "daemon")
	cmd.Env = append(os.Environ(), "ZAPTERM_TEST_DAEMON=sem-socket")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	saiu := make(chan error, 1)
	go func() { saiu <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-saiu })

	// Aguarda o processo adquirir o lock.
	for range 100 {
		if pid, held := lockHolderPID(); held && pid == cmd.Process.Pid {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid, held := lockHolderPID(); !held || pid != cmd.Process.Pid {
		t.Fatalf("lockHolderPID = (%d, %v), esperado (%d, true)", pid, held, cmd.Process.Pid)
	}
	if err := Stop(); err != nil {
		t.Fatalf("Stop sem socket falhou: %v", err)
	}
	if lockHeld() {
		t.Fatal("lock deveria ter sido liberado após Stop")
	}
}

func TestStartRetryQuandoAnteriorSaiSemSocket(t *testing.T) {
	preparar(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "daemon")
	cmd.Env = append(os.Environ(), "ZAPTERM_TEST_DAEMON=sem-socket-sai")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	saiu := make(chan error, 1)
	go func() { saiu <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-saiu })

	for range 100 {
		if lockHeld() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !lockHeld() {
		t.Fatal("daemon anterior não adquiriu o lock a tempo")
	}

	c, err := Start()
	if err != nil {
		t.Fatalf("Start deveria fazer retry e subir novo daemon: %v", err)
	}
	defer c.Close()
	if p := pid(t, c); p == cmd.Process.Pid {
		t.Fatal("conectou no processo errado")
	}
}
