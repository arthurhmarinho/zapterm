package wa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// abertosEm conta os arquivos deste processo cujo caminho tem o trecho dado.
func abertosEm(t *testing.T, trecho string) (n int) {
	t.Helper()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("sem /proc")
	}
	for _, fd := range fds {
		p, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err == nil && strings.Contains(p, trecho) {
			n++
		}
	}
	return n
}

// Os daemons de teste fecham os bancos no fim: sem isso a suíte acumula
// arquivos abertos até o limite do processo.
func TestDaemonFecha(t *testing.T) {
	// A pasta temporária do subteste leva o nome dele.
	t.Run("bancos", func(t *testing.T) {
		daemonPareado(t)
		if abertosEm(t, "TestDaemonFecha") == 0 {
			t.Fatal("a conta não vê os arquivos do daemon")
		}
	})
	if n := abertosEm(t, "TestDaemonFecha"); n != 0 {
		t.Fatalf("ficaram %d arquivos abertos", n)
	}
}
