package tui

import (
	"strings"
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestViewFooterSyncIndicator(t *testing.T) {
	m := newModel(nil)
	m.w = 120
	m.status = "online"

	// Sem sync: comportamento original intacto.
	plain := m.viewFooter()
	if strings.Contains(plain, "sincronizando") {
		t.Fatalf("rodapé não devia mostrar sync: %q", plain)
	}

	// Sync offline.
	cmd := m.onStatus(ipc.Status{
		State: "online",
		Sync:  &ipc.SyncProgress{Kind: "offline", Done: 50, Total: 200},
	})
	if cmd == nil || !m.syncTicking {
		t.Fatal("esperava tick iniciado para sync offline")
	}
	offline := m.viewFooter()
	if !strings.Contains(offline, "25% (50/200)") || !strings.Contains(offline, "online") {
		t.Fatalf("rodapé offline inesperado: %q", offline)
	}
	if !strings.Contains(offline, syncFrames[0]) {
		t.Fatalf("esperava spinner Braille no rodapé offline: %q", offline)
	}

	// Avança tick.
	_, next := m.Update(syncTickMsg{})
	if next == nil || m.syncFrame != 1 {
		t.Fatalf("tick devia avançar frame: frame=%d next=%v", m.syncFrame, next)
	}

	// Sync de histórico.
	m.onStatus(ipc.Status{
		State: "online",
		Sync:  &ipc.SyncProgress{Kind: "history", Percent: 64},
	})
	hist := m.viewFooter()
	if !strings.Contains(hist, "sincronizando histórico 64%") {
		t.Fatalf("rodapé histórico inesperado: %q", hist)
	}

	// Sync encerra e tick para.
	m.onStatus(ipc.Status{State: "online"})
	if m.sync != nil || m.syncFrame != 0 {
		t.Fatalf("sync devia ter sido limpo: sync=%v frame=%d", m.sync, m.syncFrame)
	}
	_, stop := m.Update(syncTickMsg{})
	if stop != nil || m.syncTicking {
		t.Fatalf("tick devia parar quando sync volta a nil: ticking=%v stop=%v", m.syncTicking, stop)
	}
}
