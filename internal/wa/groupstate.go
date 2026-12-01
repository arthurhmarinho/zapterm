package wa

import (
	"context"
	"errors"
	"time"

	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// groupState diz se o grupo é só de admins e se você é um (guarda por 10
// minutos; GroupInfo esquece na hora).
func (d *Daemon) groupState(ctx context.Context, chat string) (ipc.GroupState, error) {
	if jid, err := types.ParseJID(chat); err != nil || jid.Server != types.GroupServer {
		return ipc.GroupState{}, nil
	}
	c, _, err := d.groupEntry(ctx, chat)
	return c.state, err
}

// groupEntry devolve o que se sabe do grupo, do cache ou consultando. fresh
// false: o grupo mudou durante a consulta, e a resposta pode ser a velha.
func (d *Daemon) groupEntry(ctx context.Context, chat string) (c adminEntry, fresh bool, err error) {
	adminMu.Lock()
	if c, ok := adminCache[chat]; ok && time.Since(c.at) < adminTTL {
		adminMu.Unlock()
		return c, true, nil
	}
	gen := adminGen[chat]
	adminMu.Unlock()
	jid, err := types.ParseJID(chat)
	if err != nil {
		return adminEntry{}, false, err
	}
	if jid.Server != types.GroupServer {
		return adminEntry{}, false, errors.New("não é um grupo")
	}
	get := d.groupInfoFn
	if get == nil {
		get = d.cli.GetGroupInfo
	}
	info, err := get(ctx, jid)
	if err != nil {
		return adminEntry{}, false, err
	}
	c = adminEntry{at: time.Now(), state: ipc.GroupState{Announce: info.IsAnnounce}, admins: map[string]bool{}}
	for _, p := range info.Participants {
		admin := p.IsAdmin || p.IsSuperAdmin
		if d.isMe(p.JID) || d.isMe(p.PhoneNumber) || d.isMe(p.LID) {
			c.state.Admin = admin
		}
		if !admin {
			continue
		}
		for _, j := range []types.JID{p.JID, p.PhoneNumber, p.LID} {
			if j.User != "" {
				c.admins[j.ToNonAD().String()] = true
			}
		}
	}
	adminMu.Lock()
	defer adminMu.Unlock()
	if adminGen[chat] != gen { // mudou durante a consulta: não guarda a velha
		return c, false, nil
	}
	adminCache[chat] = c
	return c, true, nil
}

// cachedAdmins: quem é admin, sem rede; ok false = não se sabe.
func cachedAdmins(chat string) (map[string]bool, bool) {
	adminMu.Lock()
	defer adminMu.Unlock()
	c, ok := adminCache[chat]
	if !ok || c.admins == nil || time.Since(c.at) >= adminTTL {
		return nil, false
	}
	return c.admins, true
}

const adminTTL = 10 * time.Minute

type adminEntry struct {
	at     time.Time
	state  ipc.GroupState
	admins map[string]bool // número e LID de cada admin
}
