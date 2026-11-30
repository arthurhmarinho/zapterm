package tui

import (
	"os"
	"testing"
	"time"
)

// Os testes não tocam o cache de quem roda (recentes de emoji, gravações,
// recortes) nem dados e config: tudo vai para uma pasta temporária.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "zapterm-test-cache")
	if err != nil {
		panic(err)
	}
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		os.Setenv(v, dir)
	}
	draftSaveDelay = 5 * time.Millisecond
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
