package wa

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"

	"github.com/arthurhmarinho/zapterm/third_party/meowcaller"
)

// A meowcaller (third_party) alcança uma parte privada do whatsmeow. Este é o
// alarme para quando o whatsmeow mudar: se falhar depois de atualizá-lo, as
// chamadas não funcionam mais com essa versão (ver third_party/meowcaller/
// VENDOR.md). Não conecta.
func TestGanchoDeChamadasNoWhatsmeow(t *testing.T) {
	log := waLogger{slog.New(slog.NewTextHandler(io.Discard, nil))}
	container, err := sqlstore.New(context.Background(), "sqlite",
		"file:"+filepath.Join(t.TempDir(), "s.db")+"?_pragma=foreign_keys(1)", log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { container.Close() })
	cli := whatsmeow.NewClient(container.NewDevice(), log)
	if err := meowcaller.NewClient(cli).HookError(); err != nil {
		t.Fatalf("a meowcaller não se liga a esta versão do whatsmeow: %v", err)
	}
}
