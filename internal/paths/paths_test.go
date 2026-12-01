package paths

import (
	"os"
	"path/filepath"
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
