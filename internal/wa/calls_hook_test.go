package wa

import (
	"context"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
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

// Criar um meowcaller.NewClient muda o que o aparelho responde a quem liga:
// fora dos testes, só answer.go (que o faz com [calls] answer) e dial.go
// podem importar a biblioteca.
func TestSoOAtendimentoUsaAMeowcaller(t *testing.T) {
	files := 0
	for _, root := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			tree, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			files++
			if p := filepath.ToSlash(path); p == "../../internal/wa/answer.go" || p == "../../internal/wa/dial.go" {
				return nil
			}
			for _, i := range tree.Imports {
				if p, _ := strconv.Unquote(i.Path.Value); strings.Contains(p, "meowcaller") {
					t.Errorf("%s importa %s", path, p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 50 {
		t.Fatalf("só %d arquivos conferidos", files)
	}
}
