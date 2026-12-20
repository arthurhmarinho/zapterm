package daemonctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutostartOnStatusOff(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	// Inicialmente desligado.
	st, err := AutostartStatus()
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(dir, "autostart", "zapterm-daemon.desktop")
	if st.Path != wantPath {
		t.Fatalf("path = %q, quer %q", st.Path, wantPath)
	}
	if st.XDGEnabled {
		t.Fatal("esperava XDG autostart desligado")
	}

	// Liga e valida conteúdo.
	gotPath, err := AutostartOn()
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != wantPath {
		t.Fatalf("AutostartOn path = %q, quer %q", gotPath, wantPath)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=zapterm daemon",
		"\" daemon",
		"TryExec=",
		"Terminal=false",
		"X-GNOME-Autostart-enabled=true",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("faltou %q no .desktop:\n%s", want, content)
		}
	}
	if strings.Contains(content, " (deleted)") {
		t.Errorf("caminho com (deleted) no .desktop:\n%s", content)
	}

	// Status deve acusar ativo.
	st, err = AutostartStatus()
	if err != nil || !st.XDGEnabled {
		t.Fatalf("status após on: %+v err=%v", st, err)
	}

	// On é idempotente.
	if _, err := AutostartOn(); err != nil {
		t.Fatalf("segunda chamada a AutostartOn falhou: %v", err)
	}

	// Off remove e é idempotente.
	if _, err := AutostartOff(); err != nil {
		t.Fatalf("AutostartOff falhou: %v", err)
	}
	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Fatalf("arquivo não foi removido: %v", err)
	}
	if _, err := AutostartOff(); err != nil {
		t.Fatalf("segunda chamada a AutostartOff falhou: %v", err)
	}
	st, err = AutostartStatus()
	if err != nil || st.XDGEnabled {
		t.Fatalf("status após off: %+v err=%v", st, err)
	}
}
