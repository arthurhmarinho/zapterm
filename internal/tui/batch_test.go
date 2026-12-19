package tui

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestOnEventBatchCoalesces(t *testing.T) {
	m := newModel(nil)
	frames := make([]ipc.Frame, 0, 520)
	for i := range 500 {
		raw, _ := json.Marshal(ipc.Chat{
			JID:      fmt.Sprintf("%d@s.whatsapp.net", i%5),
			Name:     fmt.Sprintf("Chat %d", i%5),
			LastTS:   int64(i + 1),
			LastText: fmt.Sprintf("msg %d", i),
		})
		frames = append(frames, ipc.Frame{Event: ipc.EvChat, Data: raw})
	}
	for i := range 10 {
		raw, _ := json.Marshal(ipc.Status{State: "online", Me: "me@s.whatsapp.net", Name: fmt.Sprintf("n%d", i)})
		frames = append(frames, ipc.Frame{Event: ipc.EvStatus, Data: raw})
	}
	for range 10 {
		frames = append(frames, ipc.Frame{Event: ipc.EvReload})
	}

	cmd := m.onEventBatch(frames)
	if len(m.chats) != 5 {
		t.Fatalf("esperava 5 chats únicos, veio %d", len(m.chats))
	}
	// Deve ter mantido o último LastTS de cada chat.
	if m.chats[0].LastTS != 500 {
		t.Fatalf("mais recente inesperado: %+v", m.chats[0])
	}
	if m.status != "online" || m.myName != "n9" {
		t.Fatalf("último status não prevaleceu: state=%q name=%q", m.status, m.myName)
	}
	if cmd == nil {
		t.Fatal("esperava comando coalescido de reload")
	}
}
