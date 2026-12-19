package wa

import (
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// Espera entre as tentativas de conectar que o whatsmeow não refaz sozinho
// (erro que ele não considera passageiro, banimento temporário). Dobra a cada
// falha até o teto.
var (
	connectRetryBase       = 30 * time.Second
	connectRetryMax        = 5 * time.Minute
	disconnectWatchdogWait = 30 * time.Second
)

// connect conecta ao WhatsApp. Falhar não derruba o daemon: fica offline com um
// aviso e tenta de novo daqui a pouco. (O whatsmeow já reconecta sozinho quando o
// erro é de rede: InitialAutoReconnect; sobra o resto.)
func (d *Daemon) connect() {
	connect := d.connectFn
	if connect == nil {
		connect = d.cli.Connect
	}
	err := connect()
	if err == nil || errors.Is(err, whatsmeow.ErrAlreadyConnected) {
		d.resetReconnect()
		return
	}
	d.connMu.Lock()
	wait := connectRetryBase << min(d.connTries, 4)
	d.connTries++
	d.connMu.Unlock()
	wait = min(wait, connectRetryMax)
	d.log.Warn("não conectou", "err", err, "tenta de novo em", wait)
	d.setNote(fmt.Sprintf("Sem conexão com o WhatsApp (%v); tentando de novo.", err))
	d.connectLater(wait)
}

// resetReconnect limpa o estado de backoff e cancela qualquer timer de reconexão.
func (d *Daemon) resetReconnect() {
	d.connMu.Lock()
	defer d.connMu.Unlock()
	d.connTries = 0
	d.noAutoReconnect = false
	if d.connTimer != nil {
		d.connTimer.Stop()
		d.connTimer = nil
	}
}

// disableAutoReconnect impede reconexão automática (watchdog/ConnectFailure) e
// cancela o timer pendente.
func (d *Daemon) disableAutoReconnect() {
	d.connMu.Lock()
	defer d.connMu.Unlock()
	d.noAutoReconnect = true
	if d.connTimer != nil {
		d.connTimer.Stop()
		d.connTimer = nil
	}
}

// scheduleDisconnectWatchdog agenda uma tentativa única de reconexão caso o
// whatsmeow não volte sozinho depois de um Disconnected.
func (d *Daemon) scheduleDisconnectWatchdog() {
	if !d.paired() {
		return
	}
	d.connMu.Lock()
	defer d.connMu.Unlock()
	if d.connDone || d.noAutoReconnect || d.connTimer != nil {
		return
	}
	var t *time.Timer
	t = d.afterFunc(disconnectWatchdogWait, "watchdog reconexão", func() {
		d.connMu.Lock()
		if d.connTimer == t {
			d.connTimer = nil
		}
		skip := d.connDone || d.noAutoReconnect
		d.connMu.Unlock()
		if skip || d.cli.IsConnected() {
			return
		}
		d.connect()
	})
	d.connTimer = t
}

// retryableConnectFailure diz se o motivo do ConnectFailure vale tentar de novo.
func retryableConnectFailure(r events.ConnectFailureReason) bool {
	if r.IsLoggedOut() {
		return false
	}
	switch r {
	case events.ConnectFailureTempBanned,
		events.ConnectFailureClientOutdated,
		events.ConnectFailureBadUserAgent,
		events.ConnectFailureCATExpired,
		events.ConnectFailureCATInvalid:
		return false
	default:
		return true
	}
}

// connectLater agenda uma tentativa de conectar; a que já estava agendada é
// trocada pela nova.
func (d *Daemon) connectLater(wait time.Duration) {
	d.connMu.Lock()
	defer d.connMu.Unlock()
	if d.connDone {
		return
	}
	if d.connTimer != nil {
		d.connTimer.Stop()
	}
	var t *time.Timer
	t = d.afterFunc(wait, "reconectar", func() {
		d.connMu.Lock()
		if d.connTimer == t {
			d.connTimer = nil
		}
		d.connMu.Unlock()
		if d.cli.IsConnected() {
			return
		}
		d.connect()
	})
	d.connTimer = t
}

// stopConnecting cancela a tentativa agendada e recusa novas (o Run acabou).
func (d *Daemon) stopConnecting() {
	d.connMu.Lock()
	defer d.connMu.Unlock()
	d.connDone = true
	if d.connTimer != nil {
		d.connTimer.Stop()
		d.connTimer = nil
	}
}
