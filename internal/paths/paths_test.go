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

// WriteAtomic manda ao disco o arquivo novo antes do rename e a pasta depois dele:
// sem isso, uma queda de energia deixa o arquivo vazio ou o nome antigo.
func TestWriteAtomicFazFsyncDoArquivoEDaPasta(t *testing.T) {
	dir := t.TempDir()
	var visto []string
	antes := syncFile
	syncFile = func(f *os.File) error {
		st, err := f.Stat()
		if err != nil {
			return err
		}
		kind := "arquivo"
		if st.IsDir() {
			kind = "pasta"
		}
		// O rename ainda não aconteceu quando o arquivo é sincronizado.
		if kind == "arquivo" {
			if _, err := os.Stat(filepath.Join(dir, "x.json")); err == nil {
				t.Error("o arquivo foi sincronizado depois do rename")
			}
		}
		visto = append(visto, kind)
		return f.Sync()
	}
	t.Cleanup(func() { syncFile = antes })
	if err := WriteAtomic(filepath.Join(dir, "x.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if len(visto) != 2 || visto[0] != "arquivo" || visto[1] != "pasta" {
		t.Fatalf("fsync: %v, quer arquivo e depois pasta", visto)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "x.json")); string(b) != "{}" {
		t.Fatalf("conteúdo: %q", b)
	}
	// Se o fsync falha, o arquivo antigo fica e o temporário some.
	if err := os.WriteFile(filepath.Join(dir, "y.json"), []byte("velho"), 0o600); err != nil {
		t.Fatal(err)
	}
	syncFile = func(*os.File) error { return os.ErrInvalid }
	if err := WriteAtomic(filepath.Join(dir, "y.json"), []byte("novo")); err == nil {
		t.Fatal("o erro do fsync foi engolido")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "y.json")); string(b) != "velho" {
		t.Fatalf("y.json virou %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Fatalf("temporários: %v", left)
	}
}
