package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestQuickCheck(t *testing.T) {
	p := filepath.Join(t.TempDir(), "z.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 300 {
		_, err := s.SaveMessage(ipc.Message{ID: "m" + strings.Repeat("x", 5) + string(rune('a'+i%26)) + time.Duration(i).String(),
			Chat: "c@s.whatsapp.net", Sender: "c@s.whatsapp.net", TS: int64(i), Kind: "text", Text: strings.Repeat("texto ", 40)}, nil, false, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := QuickCheck(p); err != nil || got != "ok" {
		t.Fatalf("banco são: %q %v", got, err)
	}
	// Estraga uma página do meio do arquivo.
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 4096*4 {
		t.Fatalf("banco pequeno demais para o teste: %d bytes", len(b))
	}
	for i := 4096 * 2; i < 4096*3; i++ {
		b[i] = 0xAB
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := QuickCheck(p); err == nil && got == "ok" {
		t.Fatal("banco estragado passou no quick_check")
	}
}

func TestQuickCheckNaoCriaOArquivo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nao-existe.db")
	if _, err := QuickCheck(p); err == nil {
		t.Fatal("devia falhar: o arquivo não existe")
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("o doctor criou um banco vazio")
	}
}
