package wa

import (
	"context"
	"slices"
	"strings"

	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// contacts lista quem está na sua agenda e ainda não tem conversa, para a
// busca. O whatsmeow guarda o mesmo contato pelo número e pelo LID; aqui cada
// pessoa aparece uma vez.
func (d *Daemon) contacts(ctx context.Context) ([]ipc.Chat, error) {
	all, err := d.cli.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[types.JID]bool{}
	out := []ipc.Chat{}
	for raw, c := range all {
		name := firstNonEmpty(c.FullName, c.FirstName)
		if name == "" {
			continue // só visto em grupo: não está na agenda
		}
		jid := d.normalize(ctx, raw)
		if jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer || d.isMe(jid) || seen[jid] {
			continue
		}
		seen[jid] = true
		if d.st.Listable(jid.String()) || d.st.IsLocked(jid.String()) {
			continue // já está na lista, ou trancada no celular
		}
		out = append(out, ipc.Chat{JID: jid.String(), Name: name, Kind: "dm", LastStatus: -1})
	}
	slices.SortFunc(out, func(a, b ipc.Chat) int {
		if c := strings.Compare(fold(a.Name), fold(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.JID, b.JID)
	})
	return out, nil
}
