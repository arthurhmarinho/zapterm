package wa

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Nomes ao vivo: contato salvo ou renomeado no celular, nome de perfil e nome
// de empresa que mudaram. A carga completa da agenda manda milhares de
// eventos de uma vez; aqui eles se juntam e viram um aviso só.

const (
	namesDelay = 500 * time.Millisecond
	namesMany  = 20 // acima disso a lista recarrega inteira
)

// nameChanged anota de quem o nome pode ter mudado.
func (d *Daemon) nameChanged(ctx context.Context, jids ...types.JID) {
	d.namesMu.Lock()
	defer d.namesMu.Unlock()
	if d.namesPending == nil {
		d.namesPending = map[types.JID]bool{}
	}
	for _, j := range jids {
		if j = d.normalize(ctx, j); j.Server == types.DefaultUserServer || j.Server == types.HiddenUserServer {
			d.namesPending[j] = true
		}
	}
	if len(d.namesPending) > 0 && d.namesTimer == nil {
		d.namesTimer = d.afterFunc(namesDelay, "nomes", d.flushNames)
	}
}

// flushNames avisa as TUIs: os nomes atuais e as conversas que eles mudam.
func (d *Daemon) flushNames() {
	d.namesMu.Lock()
	jids := d.namesPending
	d.namesPending, d.namesTimer = nil, nil
	d.namesMu.Unlock()
	if !d.paired() {
		return
	}
	ctx := context.Background()
	names := map[string]string{}
	for j := range jids {
		// Contato apagado volta ao nome de perfil ou ao número.
		names[j.String()] = d.contactName(ctx, j, "")
	}
	membersMu.Lock()
	clear(members) // a lista do "@" guarda os nomes
	membersMu.Unlock()
	d.srv.Broadcast(ipc.EvNames, names)
	if len(jids) > namesMany {
		d.srv.Broadcast(ipc.EvReload, nil)
		return
	}
	for j := range jids {
		if d.st.Listable(j.String()) {
			d.pushChat(j.String())
		}
	}
}

func (d *Daemon) onPushNameSetting(e *events.PushNameSetting) {
	d.mu.Lock()
	state, name := d.status.State, d.status.Name
	d.mu.Unlock()
	if d.cli.Store.PushName != name {
		d.setStatus(state) // o whatsmeow já guardou; avisa as TUIs
	}
}
