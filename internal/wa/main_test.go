package wa

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

// Os testes não tocam nada de quem roda: pastas numa temporária, sem abrir
// terminal e sem mandar o resumo de não lidas para a barra.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "zapterm-test-wa")
	if err != nil {
		panic(err)
	}
	for _, v := range []string{"XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		os.Setenv(v, dir)
	}
	startTerminal = func(*exec.Cmd) error { return errors.New("teste não abre terminal") }
	noctaliaBin = "zapterm-teste-sem-noctalia"
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
