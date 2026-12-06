package wa

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// App state corrompido: quando o LTHash não confere nem a partir do snapshot
// do servidor, a coleção para no tempo (as mudanças do celular não chegam e
// todo envio leva 409). A saída é a do WhatsApp Web: pedir ao celular uma
// cópia completa dela ("fatal recovery"). O whatsmeow aplica a resposta
// sozinho e avisa com AppStateSyncComplete{Recovery: true}.

const (
	recoveryInterval = 5 * time.Minute  // entre pedidos da mesma coleção: não inundar o celular
	recoverySendTime = 30 * time.Second // para o pedido sair
	recoveryWait     = 30 * time.Second // quanto um envio espera a cópia
	recoveryMargin   = 5 * time.Second  // sobra do prazo do pedido para reenviar
	recoveryEvents   = 10 * time.Minute // quanto os eventos ficam ligados: o celular pode demorar
)

var (
	errAppStateStale = errors.New("configurações fora de sincronia com o celular: " +
		"pedi uma cópia ao celular, tente de novo em instantes (o celular precisa estar online)")
	errAppStateRefused = errors.New("o WhatsApp recusou a mudança (detalhes no daemon.log)")
)

// recoveries controla os pedidos de cópia, por coleção. O valor zero serve.
type recoveries struct {
	mu      sync.Mutex
	sending map[appstate.WAPatchName]bool
	last    map[appstate.WAPatchName]time.Time
	waiting map[appstate.WAPatchName]chan struct{} // fecha quando a cópia chega
	holds   int                                    // quem precisa dos eventos da carga completa
}

// start reserva um pedido: no máximo um saindo por coleção, e um a cada
// recoveryInterval.
func (r *recoveries) start(name appstate.WAPatchName, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.last[name]; r.sending[name] || ok && now.Sub(last) < recoveryInterval {
		return false
	}
	if r.sending == nil {
		r.sending, r.last = map[appstate.WAPatchName]bool{}, map[appstate.WAPatchName]time.Time{}
	}
	r.sending[name], r.last[name] = true, now
	return true
}

// sent encerra o envio do pedido. O que não saiu não conta para o intervalo.
func (r *recoveries) sent(name appstate.WAPatchName, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sending, name)
	if err != nil {
		delete(r.last, name)
	}
}

// arrival é o canal que fecha quando chegar a próxima cópia da coleção.
// Pegue antes de provocar o pedido, para a resposta não escapar.
func (r *recoveries) arrival(name appstate.WAPatchName) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := r.waiting[name]
	if ch == nil {
		if r.waiting == nil {
			r.waiting = map[appstate.WAPatchName]chan struct{}{}
		}
		ch = make(chan struct{})
		r.waiting[name] = ch
	}
	return ch
}

// recovered acorda quem espera a cópia da coleção.
func (r *recoveries) recovered(name appstate.WAPatchName) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch := r.waiting[name]; ch != nil {
		close(ch)
		delete(r.waiting, name)
	}
}

// holdEvents liga o EmitAppStateEventsOnFullSync até o release. A carga do
// início e as recuperações se sobrepõem: só o último a sair desliga.
func (r *recoveries) holdEvents(flag *bool) (release func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holds++
	*flag = true
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.holds--
		*flag = r.holds > 0
	}
}

// awaitRecovery espera a cópia chegar; false se o prazo ou o ctx acabar antes.
func awaitRecovery(ctx context.Context, arrived <-chan struct{}, wait time.Duration) bool {
	select {
	case <-arrived:
		return true
	default:
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-arrived:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	return false
}

// corruptAppState: o estado local não confere com o do servidor.
func corruptAppState(err error) bool {
	return errors.Is(err, appstate.ErrMismatchingLTHash) || errors.Is(err, appstate.ErrMismatchingPatchMAC)
}

// appStateConflict: o envio falhou por estar o estado local atrasado ou
// corrompido. O código do servidor só aparece no texto do erro.
func appStateConflict(err error) bool {
	return corruptAppState(err) ||
		errors.Is(err, whatsmeow.ErrAppStateUpdate) && strings.Contains(err.Error(), `code="409"`)
}

// requestAppStateRecovery pede ao celular a cópia da coleção, sem esperar.
func (d *Daemon) requestAppStateRecovery(name appstate.WAPatchName) {
	if !d.recovery.start(name, time.Now()) {
		return
	}
	arrived := d.recovery.arrival(name)
	// Com os eventos ligados, o que a cópia traz (fixadas, listas, favoritas,
	// trancadas) chega ao banco e às TUIs.
	release := d.recovery.holdEvents(&d.cli.EmitAppStateEventsOnFullSync)
	d.goSafe("app state: cópia do celular", func() {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), recoverySendTime)
		defer cancel()
		d.log.Info("app state: pedindo cópia ao celular", "patch", name)
		err := d.sendRecoveryRequest(ctx, name)
		d.recovery.sent(name, err)
		if err != nil {
			d.log.Warn("app state: pedido de cópia ao celular", "patch", name, "err", err)
			return
		}
		if !awaitRecovery(context.Background(), arrived, recoveryEvents) {
			d.log.Warn("app state: o celular ainda não mandou a cópia", "patch", name)
		}
	})
}

func (d *Daemon) sendRecoveryRequest(ctx context.Context, name appstate.WAPatchName) error {
	if d.recoveryFn != nil {
		return d.recoveryFn(ctx, name)
	}
	_, err := d.cli.SendPeerMessage(ctx, whatsmeow.BuildAppStateRecoveryRequest(name))
	return err
}

func (d *Daemon) onAppStateSyncError(e *events.AppStateSyncError) {
	if corruptAppState(e.Error) {
		d.requestAppStateRecovery(e.Name)
	}
}

func (d *Daemon) onAppStateSyncComplete(e *events.AppStateSyncComplete) {
	if !e.Recovery {
		return // carga completa comum: refreshAppState avisa ao terminar
	}
	d.log.Info("app state: cópia do celular aplicada (AppStateSyncComplete, Recovery)",
		"patch", e.Name, "versao", e.Version)
	if err := d.st.MarkDone(d.recoveredKey(e.Name)); err != nil {
		d.log.Warn("app state: marcando a recuperação", "patch", e.Name, "err", err)
	}
	d.recovery.recovered(e.Name)
	d.srv.Broadcast(ipc.EvReload, nil) // arquivadas, fixadas e silenciadas mudaram
	d.scheduleUnreadPush()
}

// recoveredKey marca no banco que a coleção veio de uma cópia do celular.
// Vale por pareamento (o JID leva o número do aparelho).
func (d *Daemon) recoveredKey(name appstate.WAPatchName) string {
	return "appstate_recuperado:" + d.cli.Store.GetJID().String() + ":" + string(name)
}

// needsFullSync: a coleção ainda pode ter a carga completa pedida no início.
// A que foi recuperada não: a carga apagaria o estado bom para tropeçar de
// novo no snapshot do servidor.
func (d *Daemon) needsFullSync(name appstate.WAPatchName) bool {
	return !d.st.Done(d.recoveredKey(name))
}

// sendAppState manda a mudança. Se o estado local estiver fora de sincronia,
// pede a cópia ao celular, espera e tenta uma vez mais. O erro volta curto:
// o XML do servidor fica só no log.
func (d *Daemon) sendAppState(ctx context.Context, patch appstate.PatchInfo) error {
	// Antes de enviar: o próprio envio já pode disparar o pedido
	// (AppStateSyncError).
	arrived := d.recovery.arrival(patch.Type)
	err := d.pushAppState(ctx, patch)
	if appStateConflict(err) {
		d.log.Warn("app state: envio em conflito", "patch", patch.Type, "err", err)
		d.requestAppStateRecovery(patch.Type)
		wait := recoveryWait
		if deadline, ok := ctx.Deadline(); ok {
			wait = min(wait, time.Until(deadline)-recoveryMargin)
		}
		if !awaitRecovery(ctx, arrived, wait) {
			return errAppStateStale
		}
		if err = d.pushAppState(ctx, patch); appStateConflict(err) {
			d.log.Warn("app state: conflito mesmo com a cópia", "patch", patch.Type, "err", err)
			return errAppStateStale
		}
	}
	if errors.Is(err, whatsmeow.ErrAppStateUpdate) {
		d.log.Warn("app state: envio recusado", "patch", patch.Type, "err", err)
		return errAppStateRefused
	}
	return err
}

func (d *Daemon) pushAppState(ctx context.Context, patch appstate.PatchInfo) error {
	if d.appStateFn != nil {
		return d.appStateFn(ctx, patch)
	}
	return d.cli.SendAppState(ctx, patch)
}
