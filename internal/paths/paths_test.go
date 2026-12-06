package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A demonstração troca as duas pastas: nada pode cair nas de verdade.
func TestPastasTrocadasPeloAmbiente(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	alt := t.TempDir()
	t.Setenv("ZAPTERM_DATA_DIR", filepath.Join(alt, "data"))
	t.Setenv("ZAPTERM_CACHE_DIR", filepath.Join(alt, "cache"))
	if d, err := DataDir(); err != nil || d != filepath.Join(alt, "data") {
		t.Fatalf("dados: %q %v", d, err)
	}
	if d, err := AvatarDir(); err != nil || d != filepath.Join(alt, "cache", "avatars") {
		t.Fatalf("cache: %q %v", d, err)
	}
	if es, _ := os.ReadDir(home); len(es) != 0 {
		t.Fatalf("criou na pasta de verdade: %v", es)
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	for _, want := range []string{"um", "dois"} {
		if err := WriteAtomic(p, []byte(want)); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Fatalf("conteúdo: %q", b)
		}
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("permissão: %v", st.Mode())
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Fatalf("sobrou temporário: %v", es)
	}
}

func TestLogGiraNoLimite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "daemon.log")
	// Já passou do limite ao abrir: o antigo vira .1.
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenRotatingLog(p, 100-1)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p + ".1"); len(b) != 100 {
		t.Fatalf(".1 tem %d bytes, quer 100", len(b))
	}
	if st, _ := os.Stat(p); st.Size() != 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("log novo: %v", st)
	}
	// Escrevendo: gira quando a próxima linha estoura, sem partir linha.
	linha := strings.Repeat("b", 39) + "\n" // 40 bytes
	for range 7 {
		if _, err := l.Write([]byte(linha)); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()
	atual, _ := os.ReadFile(p)
	velho, _ := os.ReadFile(p + ".1")
	if len(atual) > 99 || len(velho) > 99 {
		t.Fatalf("passou do limite: atual %d, antigo %d", len(atual), len(velho))
	}
	if len(atual)%40 != 0 || len(velho)%40 != 0 {
		t.Fatalf("uma linha foi partida: %d %d", len(atual), len(velho))
	}
	if len(atual) == 0 || len(velho) == 0 {
		t.Fatalf("não girou: %d %d", len(atual), len(velho))
	}
}
