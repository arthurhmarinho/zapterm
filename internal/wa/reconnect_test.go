package wa

import (
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func novoDaemonReconectar(t *testing.T) *Daemon {
	t.Helper()
	d, _ := daemonPareado(t)
	srv, err := ipc.Listen(filepath.Join(t.TempDir(), "r.sock"), d.handle, d.log)
	if err != nil {
		t.Fatal(err)
	}
	d.srv = srv
	t.Cleanup(func() {
		d.stopConnecting()
		d.srv.Close()
	})
	return d
}

func TestConnectErrAlreadyConnected(t *testing.T) {
	d := novoDaemonReconectar(t)
	d.connMu.Lock()
	d.connTries = 3
	d.noAutoReconnect = true
	d.connTimer = time.AfterFunc(time.Hour, func() {})
	d.connMu.Unlock()

	d.connectFn = func() error { return whatsmeow.ErrAlreadyConnected }
	d.connect()

	d.connMu.Lock()
	tries, timer, noAuto := d.connTries, d.connTimer, d.noAutoReconnect
	d.connMu.Unlock()
	if tries != 0 || timer != nil || noAuto {
		t.Fatalf("estado não limpo: tries=%d timer=%v noAuto=%v", tries, timer, noAuto)
	}
	d.mu.Lock()
	note := d.status.Note
	d.mu.Unlock()
	if note != "" {
		t.Fatalf("nota inesperada: %q", note)
	}
}

func TestEventConnectedResetsReconnect(t *testing.T) {
	d := novoDaemonReconectar(t)
	d.connMu.Lock()
	d.connTries = 4
	d.noAutoReconnect = true
	d.connTimer = time.AfterFunc(time.Hour, func() {})
	d.connMu.Unlock()

	d.onEvent(&events.Connected{})

	d.connMu.Lock()
	tries, timer, noAuto := d.connTries, d.connTimer, d.noAutoReconnect
	d.connMu.Unlock()
	if tries != 0 || timer != nil || noAuto {
		t.Fatalf("Connected não resetou estado: tries=%d timer=%v noAuto=%v", tries, timer, noAuto)
	}
}

func TestConnectFailureRetryPolicy(t *testing.T) {
	oldBase := connectRetryBase
	connectRetryBase = 15 * time.Millisecond
	t.Cleanup(func() { connectRetryBase = oldBase })

	d := novoDaemonReconectar(t)
	chamadas := make(chan struct{}, 2)
	d.connectFn = func() error {
		chamadas <- struct{}{}
		return nil
	}

	// Transitório: agenda reconexão.
	d.onEvent(&events.ConnectFailure{Reason: events.ConnectFailureServiceUnavailable})
	select {
	case <-chamadas:
	case <-time.After(time.Second):
		t.Fatal("ConnectFailureServiceUnavailable não agendou reconexão")
	}

	// Permanente: não agenda reconexão.
	d.onEvent(&events.ConnectFailure{Reason: events.ConnectFailureBadUserAgent})
	d.connMu.Lock()
	timer, noAuto := d.connTimer, d.noAutoReconnect
	d.connMu.Unlock()
	if !noAuto || timer != nil {
		t.Fatalf("ConnectFailureBadUserAgent devia bloquear reconexão: noAuto=%v timer=%v", noAuto, timer)
	}
	select {
	case <-chamadas:
		t.Fatal("ConnectFailureBadUserAgent não devia reconectar")
	case <-time.After(60 * time.Millisecond):
	}
}

func TestDisconnectedWatchdogAndStreamReplaced(t *testing.T) {
	oldWait := disconnectWatchdogWait
	disconnectWatchdogWait = 20 * time.Millisecond
	t.Cleanup(func() { disconnectWatchdogWait = oldWait })

	d := novoDaemonReconectar(t)
	chamadas := make(chan struct{}, 2)
	d.connectFn = func() error {
		chamadas <- struct{}{}
		return nil
	}

	// Disconnected dispara watchdog.
	d.onEvent(&events.Disconnected{})
	select {
	case <-chamadas:
	case <-time.After(time.Second):
		t.Fatal("watchdog pós-Disconnected não tentou reconectar")
	}

	// StreamReplaced impede watchdog.
	d.onEvent(&events.StreamReplaced{})
	d.onEvent(&events.Disconnected{})
	select {
	case <-chamadas:
		t.Fatal("watchdog não devia reconectar após StreamReplaced")
	case <-time.After(80 * time.Millisecond):
	}
}
