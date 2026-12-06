package wa

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// ambienteDoDaemon aponta dados, cache e socket para pastas do teste, com uma
// sessão já pareada em session.db. Devolve o caminho do socket.
func ambienteDoDaemon(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	t.Setenv("ZAPTERM_DATA_DIR", data)
	t.Setenv("ZAPTERM_CACHE_DIR", t.TempDir())
	// Sem D-Bus: o teste não pode mexer nas notificações de quem o roda.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nao/existe")
	sock := filepath.Join(t.TempDir(), "d.sock")
	t.Setenv("ZAPTERM_SOCKET", sock)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	container, err := sqlstore.New(context.Background(), "sqlite",
		"file:"+filepath.Join(data, "session.db")+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", waLogger{log})
	if err != nil {
		t.Fatal(err)
	}
	dev := container.NewDevice()
	jid := types.NewADJID("5511900000000", 0, 7)
	dev.ID = &jid
	dev.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := dev.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
	container.Close()
	return sock
}

// Sem rede ao subir, o daemon pareado continua vivo e fica offline: antes,
// o erro de Connect derrubava o Run (e o usuário ficava sem a TUI).
func TestSemRedeAoSubirOQueFicaEOffline(t *testing.T) {
	caminho := ambienteDoDaemon(t)
	// Uma porta fechada: o dial falha na hora.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	proxy, _ := url.Parse("http://" + addr)
	clientSetup = func(c *whatsmeow.Client) {
		c.SetProxy(func(*http.Request) (*url.URL, error) { return proxy, nil })
	}
	t.Cleanup(func() { clientSetup = nil })

	ctx, cancel := context.WithCancel(context.Background())
	fim := make(chan error, 1)
	go func() {
		fim <- Run(ctx, Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}()
	saiu := false
	t.Cleanup(func() {
		cancel()
		if !saiu {
			<-fim
		}
	})

	select {
	case err := <-fim:
		saiu = true
		t.Fatalf("o Run saiu sem rede: %v", err)
	case <-time.After(time.Second):
	}

	cli, err := ipc.Dial(caminho)
	if err != nil {
		t.Fatalf("o daemon não atende: %v", err)
	}
	defer cli.Close()
	var st ipc.Status
	if err := cli.Call(ipc.Request{Op: ipc.OpStatus}, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != "offline" {
		t.Fatalf("estado = %q, quer offline", st.State)
	}
}

// O erro que o whatsmeow não refaz sozinho também não derruba: o daemon avisa,
// fica offline e tenta de novo, com espera crescente.
func TestConectarQueFalhaTentaDeNovo(t *testing.T) {
	connectRetryBase = 10 * time.Millisecond
	t.Cleanup(func() { connectRetryBase = 30 * time.Second })
	d, _ := daemonPareado(t)
	d.srv = nil
	d.srv, _ = ipc.Listen(filepath.Join(t.TempDir(), "c.sock"), d.handle, d.log)
	t.Cleanup(func() { d.stopConnecting(); d.srv.Close() })
	chamadas := make(chan struct{}, 10)
	falhas := 2
	d.connectFn = func() error {
		chamadas <- struct{}{}
		if falhas > 0 {
			falhas--
			return errors.New("recusado")
		}
		return nil
	}
	d.connect()
	if d.status.State != "offline" || d.status.Note == "" {
		t.Fatalf("status = %+v", d.status)
	}
	for i := 0; i < 3; i++ {
		select {
		case <-chamadas:
		case <-time.After(2 * time.Second):
			t.Fatalf("só %d tentativas", i)
		}
	}
	time.Sleep(50 * time.Millisecond)
	d.connMu.Lock()
	defer d.connMu.Unlock()
	if d.connTries != 0 {
		t.Fatalf("depois de conectar as falhas seguidas valem %d", d.connTries)
	}
}
