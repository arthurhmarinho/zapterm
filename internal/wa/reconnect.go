package wa

import (
	"fmt"
	"time"
)

// Espera entre as tentativas de conectar que o whatsmeow não refaz sozinho
// (erro que ele não considera passageiro, banimento temporário). Dobra a cada
// falha até o teto.
var (
	connectRetryBase = 30 * time.Second
	connectRetryMax  = 5 * time.Minute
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
	if err == nil {
		d.connMu.Lock()
		d.connTries = 0
		d.connMu.Unlock()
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
	d.connTimer = d.afterFunc(wait, "reconectar", func() {
		if d.cli.IsConnected() {
			return
		}
		d.connect()
	})
}

// stopConnecting cancela a tentativa agendada e recusa novas (o Run acabou).
func (d *Daemon) stopConnecting() {
	d.connMu.Lock()
	defer d.connMu.Unlock()
	d.connDone = true
	if d.connTimer != nil {
		d.connTimer.Stop()
	}
}
