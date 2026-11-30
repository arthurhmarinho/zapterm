package outbox

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

func TestOutboxNoDisco(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	it := Item{ID: "a", Req: ipc.Request{Op: ipc.OpSend, Chat: "c", Text: "oi", Mentions: []string{"x"}, ReplyTo: "q"}, State: Sending}
	if err := Put("", it); err == nil {
		t.Fatal("gravou sem conta")
	}
	if err := Put("1", it); err != nil {
		t.Fatal(err)
	}
	f, _ := paths.Outbox("1")
	if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	it.State = Failed
	if err := Put("1", it); err != nil {
		t.Fatal(err)
	}
	items, err := Load("1")
	if err != nil || len(items) != 1 || items[0].State != Failed || items[0].Req.Mentions[0] != "x" || items[0].Req.ReplyTo != "q" {
		t.Fatalf("%+v %v", items, err)
	}
	if l, _ := Load("2"); len(l) != 0 {
		t.Fatal("vazou para outra conta")
	}
	// Descartado por outra TUI não volta.
	Remove("1", "a")
	Update("1", it)
	if l, _ := Load("1"); len(l) != 0 {
		t.Fatalf("voltou: %+v", l)
	}
	if _, err := os.Stat(f); err == nil {
		t.Fatal("o arquivo vazio ficou")
	}
	// Ilegível: guardado à parte, sem travar o envio.
	os.WriteFile(f, []byte("{"), 0o600)
	if _, err := Load("1"); err == nil {
		t.Fatal("leu lixo")
	}
	if err := Put("1", it); err != nil {
		t.Fatal(err)
	}
	if err := Forget("1"); err != nil {
		t.Fatal(err)
	}
	if l, _ := Load("1"); len(l) != 0 {
		t.Fatal("não esqueceu")
	}
}

// Várias escrevendo ao mesmo tempo (duas TUIs e o daemon): nada se perde.
func TestEscritaConcorrente(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Put("1", Item{ID: fmt.Sprint(i)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if l, _ := Load("1"); len(l) != 30 {
		t.Fatalf("%d", len(l))
	}
}

func TestDonoVivo(t *testing.T) {
	if !Alive(Self()) {
		t.Fatal("este processo não está vivo?")
	}
	for _, o := range []string{"", "1", fmt.Sprintf("%d:1", os.Getpid()), "999999999:5"} {
		if Alive(o) {
			t.Errorf("%q vivo", o)
		}
	}
}
