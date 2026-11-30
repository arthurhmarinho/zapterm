package wa

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// groupState diz se o grupo é só de admins e se você é um (guarda por 10
// minutos; GroupInfo esquece na hora).
func (d *Daemon) groupState(ctx context.Context, chat string) (ipc.GroupState, error) {
	adminMu.Lock()
	if c, ok := adminCache[chat]; ok && time.Since(c.at) < 10*time.Minute {
		adminMu.Unlock()
		return c.state, nil
	}
	gen := adminGen[chat]
	adminMu.Unlock()
	jid, err := types.ParseJID(chat)
	if err != nil || jid.Server != types.GroupServer {
		return ipc.GroupState{}, nil
	}
	get := d.groupInfoFn
	if get == nil {
		get = d.cli.GetGroupInfo
	}
	info, err := get(ctx, jid)
	if err != nil {
		return ipc.GroupState{}, err
	}
	st := ipc.GroupState{Announce: info.IsAnnounce}
	for _, p := range info.Participants {
		if d.isMe(p.JID) || d.isMe(p.PhoneNumber) || d.isMe(p.LID) {
			st.Admin = p.IsAdmin || p.IsSuperAdmin
		}
	}
	adminMu.Lock()
	if adminGen[chat] == gen { // mudou durante a consulta: não guarda a velha
		adminCache[chat] = adminEntry{time.Now(), st}
	}
	adminMu.Unlock()
	return st, nil
}

type adminEntry struct {
	at    time.Time
	state ipc.GroupState
}
