package wa

import (
	"context"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

type pendingHistoryOp struct {
	chat, id string
	editEvt  *events.Message // nil = apenas applyPending
	protoEvt *events.Message // mensagem de protocolo/mudança adiada para fora da transação
}

type historyCache struct {
	norm    map[types.JID]types.JID
	names   map[types.JID]string
	postOps []pendingHistoryOp
}

func newHistoryCache() *historyCache {
	return &historyCache{
		norm:  map[types.JID]types.JID{},
		names: map[types.JID]string{},
	}
}

func (d *Daemon) normCached(ctx context.Context, cache *historyCache, jid types.JID) types.JID {
	if cache == nil {
		return d.normalize(ctx, jid)
	}
	key := jid.ToNonAD()
	if got, ok := cache.norm[key]; ok {
		return got
	}
	got := d.normalize(ctx, key)
	cache.norm[key] = got
	return got
}

func (d *Daemon) contactNameCached(ctx context.Context, cache *historyCache, jid types.JID, pushName string) string {
	if cache == nil {
		return d.contactName(ctx, jid, pushName)
	}
	key := jid.ToNonAD()
	n, ok := cache.names[key]
	if !ok {
		n = d.knownName(ctx, key)
		cache.names[key] = n
	}
	if n != "" {
		return n
	}
	if pushName != "" {
		return pushName
	}
	if key.Server == types.DefaultUserServer {
		return "+" + key.User
	}
	return key.User
}

var (
	offlineSyncIdleWait = 45 * time.Second
	historySyncIdleWait = 15 * time.Second
	historyBatchSize    = 500
)

type syncState struct {
	mu            sync.Mutex
	active        bool
	kind          string // "offline" ou "history"
	done          int
	total         int
	percent       int
	lastBroadcast time.Time
	idleTimer     *time.Timer
}

func (d *Daemon) startOfflineSync(total int) {
	if total <= 0 {
		return
	}
	d.sync.mu.Lock()
	if d.sync.idleTimer != nil {
		d.sync.idleTimer.Stop()
	}
	d.sync.active = true
	d.sync.kind = "offline"
	d.sync.done = 0
	d.sync.total = total
	d.sync.percent = 0
	d.sync.idleTimer = time.AfterFunc(offlineSyncIdleWait, func() {
		d.finishOfflineSync(0, true)
	})
	d.sync.mu.Unlock()
	d.log.Info("sincronização offline iniciada", "total", total)
	d.broadcastSyncStatus(true)
}

func (d *Daemon) noteOfflineItem() {
	d.sync.mu.Lock()
	if !d.sync.active || d.sync.kind != "offline" {
		d.sync.mu.Unlock()
		return
	}
	d.sync.done++
	if d.sync.total > 0 {
		d.sync.percent = min(100, d.sync.done*100/d.sync.total)
	}
	if d.sync.idleTimer != nil {
		d.sync.idleTimer.Reset(offlineSyncIdleWait)
	}
	d.sync.mu.Unlock()
	d.broadcastSyncStatus(false)
}

func (d *Daemon) inOfflineBulk() bool {
	d.sync.mu.Lock()
	defer d.sync.mu.Unlock()
	return d.sync.active && d.sync.kind == "offline"
}

func (d *Daemon) finishOfflineSync(count int, fromWatchdog bool) {
	d.sync.mu.Lock()
	if !d.sync.active || d.sync.kind != "offline" {
		d.sync.mu.Unlock()
		return
	}
	if d.sync.idleTimer != nil {
		d.sync.idleTimer.Stop()
		d.sync.idleTimer = nil
	}
	done := d.sync.done
	d.sync.active = false
	d.sync.kind = ""
	d.sync.done = 0
	d.sync.total = 0
	d.sync.percent = 0
	d.sync.lastBroadcast = time.Time{}
	d.sync.mu.Unlock()

	if fromWatchdog {
		d.log.Warn("sincronização offline encerrada por inatividade", "recebidas", done)
	} else {
		d.log.Info("mensagens offline recebidas", "count", count, "processadas", done)
	}
	d.broadcastSyncStatus(true)
	if d.srv != nil {
		d.srv.Broadcast(ipc.EvReload, nil)
	}
	d.scheduleUnreadPush()
}

func (d *Daemon) updateHistorySync(percent int) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	d.sync.mu.Lock()
	if d.sync.active && d.sync.kind == "offline" {
		d.sync.mu.Unlock()
		return
	}
	if percent >= 100 {
		if d.sync.idleTimer != nil {
			d.sync.idleTimer.Stop()
			d.sync.idleTimer = nil
		}
		wasActive := d.sync.active
		d.sync.active = false
		d.sync.kind = ""
		d.sync.done = 0
		d.sync.total = 0
		d.sync.percent = 0
		d.sync.lastBroadcast = time.Time{}
		d.sync.mu.Unlock()
		if wasActive {
			d.broadcastSyncStatus(true)
		}
		return
	}
	started := !d.sync.active
	d.sync.active = true
	d.sync.kind = "history"
	d.sync.done = 0
	d.sync.total = 0
	d.sync.percent = percent
	if d.sync.idleTimer != nil {
		d.sync.idleTimer.Stop()
	}
	d.sync.idleTimer = time.AfterFunc(historySyncIdleWait, d.finishHistorySync)
	d.sync.mu.Unlock()
	d.broadcastSyncStatus(started)
}

func (d *Daemon) finishHistorySync() {
	d.sync.mu.Lock()
	if !d.sync.active || d.sync.kind != "history" {
		d.sync.mu.Unlock()
		return
	}
	if d.sync.idleTimer != nil {
		d.sync.idleTimer.Stop()
		d.sync.idleTimer = nil
	}
	d.sync.active = false
	d.sync.kind = ""
	d.sync.done = 0
	d.sync.total = 0
	d.sync.percent = 0
	d.sync.lastBroadcast = time.Time{}
	d.sync.mu.Unlock()
	d.broadcastSyncStatus(true)
}

func (d *Daemon) clearSyncState() {
	d.sync.mu.Lock()
	wasActive := d.sync.active
	if d.sync.idleTimer != nil {
		d.sync.idleTimer.Stop()
		d.sync.idleTimer = nil
	}
	d.sync.active = false
	d.sync.kind = ""
	d.sync.done = 0
	d.sync.total = 0
	d.sync.percent = 0
	d.sync.lastBroadcast = time.Time{}
	d.sync.mu.Unlock()
	if wasActive {
		d.broadcastSyncStatus(true)
	}
}

const syncBroadcastMinInterval = 250 * time.Millisecond

func (d *Daemon) broadcastSyncStatus(force bool) {
	now := time.Now()
	d.sync.mu.Lock()
	if !force && d.sync.active && !d.sync.lastBroadcast.IsZero() && now.Sub(d.sync.lastBroadcast) < syncBroadcastMinInterval {
		d.sync.mu.Unlock()
		return
	}
	var prog *ipc.SyncProgress
	if d.sync.active {
		prog = &ipc.SyncProgress{
			Kind:    d.sync.kind,
			Done:    d.sync.done,
			Total:   d.sync.total,
			Percent: d.sync.percent,
		}
		d.sync.lastBroadcast = now
	}
	d.mu.Lock()
	d.status.Sync = prog
	s := d.status
	d.mu.Unlock()
	d.sync.mu.Unlock()

	if d.srv != nil {
		d.srv.Broadcast(ipc.EvStatus, s)
	}
}
