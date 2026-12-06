package wa

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/outbox"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// tempMaxAge: depois disso, o que ficou em paste/ e rec/ (print colado,
// gravação, prévia) é lixo: a TUI apaga ao enviar ou descartar, então só sobra
// o que um travamento deixou.
const tempMaxAge = 7 * 24 * time.Hour

// pruneTemp apaga de ~/.cache/zapterm/paste e rec os arquivos com mais de
// tempMaxAge que nenhum envio pendente (outbox) ainda usa.
func pruneTemp(now time.Time) (removed int, err error) {
	base, err := paths.CacheDir()
	if err != nil {
		return 0, err
	}
	inUse, err := outbox.TempInUse()
	if err != nil {
		return 0, err
	}
	for _, sub := range []string{"paste", "rec"} {
		dir := filepath.Join(base, sub)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) <= tempMaxAge || inUse[p] {
				continue
			}
			if os.Remove(p) == nil {
				removed++
			}
		}
	}
	return removed, nil
}
