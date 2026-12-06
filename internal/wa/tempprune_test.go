package wa

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
)

func TestPruneTemp(t *testing.T) {
	cache, data := t.TempDir(), t.TempDir()
	t.Setenv("ZAPTERM_CACHE_DIR", cache)
	t.Setenv("ZAPTERM_DATA_DIR", data)
	agora := time.Now()
	velho := agora.Add(-8 * 24 * time.Hour)
	novo := agora.Add(-6 * 24 * time.Hour)
	cria := func(sub, nome string, mod time.Time) string {
		dir := filepath.Join(cache, sub)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, nome)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}
	velhoPaste := cria("paste", "velho.png", velho)
	velhoPrev := cria("paste", "velho.preview.png", velho)
	velhoRec := cria("rec", "velha.ogg", velho)
	novoPaste := cria("paste", "novo.png", novo)
	novoRec := cria("rec", "nova.ogg", novo)
	emUso := cria("rec", "pendente.ogg", velho) // velha, mas um envio ainda a espera
	fora := cria("media", "velha.jpg", velho)   // outras pastas não são desta limpeza
	if err := outbox.Put("5511900000000", outbox.Item{ID: "A1", State: outbox.Failed, Req: ipc.Request{Op: ipc.OpSendAudio},
		Temp: []string{emUso}}); err != nil {
		t.Fatal(err)
	}

	n, err := pruneTemp(agora)
	if err != nil || n != 3 {
		t.Fatalf("apagou %d (%v), quer 3", n, err)
	}
	for _, p := range []string{velhoPaste, velhoPrev, velhoRec} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s devia ter sido apagado", filepath.Base(p))
		}
	}
	for _, p := range []string{novoPaste, novoRec, emUso, fora} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s devia ficar: %v", filepath.Base(p), err)
		}
	}
}

// Outbox ilegível: sem saber o que está em uso, não se apaga nada.
func TestPruneTempSemOutboxLegivelNaoApagaNada(t *testing.T) {
	cache, data := t.TempDir(), t.TempDir()
	t.Setenv("ZAPTERM_CACHE_DIR", cache)
	t.Setenv("ZAPTERM_DATA_DIR", data)
	dir := filepath.Join(cache, "rec")
	_ = os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, "velha.ogg")
	_ = os.WriteFile(p, []byte("x"), 0o600)
	velho := time.Now().Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(p, velho, velho)
	_ = os.WriteFile(filepath.Join(data, "outbox-1.json"), []byte("{não é json"), 0o600)
	if n, err := pruneTemp(time.Now()); err == nil || n != 0 {
		t.Fatalf("apagou %d (%v)", n, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("apagou com o outbox ilegível")
	}
}
