package wa

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

// ensureName: se a busca do nome do grupo falha, a próxima mensagem tenta de
// novo (antes a marca ficava e o grupo ficava sem nome até o daemon reiniciar).
func TestEnsureNameTentaDeNovoDepoisDeFalhar(t *testing.T) {
	d, _ := daemonComGrupo(t)
	novo := types.NewJID("120000000000000077", types.GroupServer)
	var chamadas atomic.Int32
	d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
		if chamadas.Add(1) == 1 {
			return nil, errors.New("sem rede")
		}
		return &types.GroupInfo{GroupName: types.GroupName{Name: "Churrasco"}}, nil
	}
	_ = d.st.UpsertChat(novo.String(), "", true, 1000, 0)
	espera := func() {
		limite := time.Now().Add(2 * time.Second)
		for time.Now().Before(limite) {
			if _, ok := d.groupNameFetch.Load(novo.String()); !ok {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	d.ensureName(novo)
	espera()
	if _, ok := d.groupNameFetch.Load(novo.String()); ok {
		t.Fatal("a busca que falhou continua marcada")
	}
	d.ensureName(novo)
	limite := time.Now().Add(2 * time.Second)
	for time.Now().Before(limite) {
		if c, err := d.st.Chat(novo.String()); err == nil && c.Name == "Churrasco" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("o nome não veio na segunda tentativa (%d chamadas)", chamadas.Load())
}

// syncCommunities é chamada a cada conexão, de goroutines diferentes; falhar e
// tentar de novo não pode ser uma corrida (rode com -race).
func TestSyncCommunitiesSemCorrida(t *testing.T) {
	d, _ := daemonPareado(t) // o cliente não está conectado: GetJoinedGroups falha na hora
	d.srv = nil
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				d.syncCommunities()
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	time.Sleep(100 * time.Millisecond)
}

// Janela aberta que fecha não vira zumbi.
func TestOpenTerminalRecolheOProcesso(t *testing.T) {
	d, _ := daemonPareado(t)
	t.Setenv("ZAPTERM_TERMINAL", "")
	var cmd *exec.Cmd
	antes := startTerminal
	startTerminal = func(c *exec.Cmd) error {
		c.Path, c.Args = "/bin/true", []string{"true"}
		cmd = c
		return c.Start()
	}
	t.Cleanup(func() { startTerminal = antes })
	d.cfg.Interface.Terminal = []string{"true"}
	if err := d.openTerminal(); err != nil {
		t.Skipf("sem terminal para o teste: %v", err)
	}
	pid := cmd.Process.Pid
	limite := time.Now().Add(2 * time.Second)
	for vivo(pid) || zumbi(pid) {
		if time.Now().After(limite) {
			t.Fatal("o processo da janela virou zumbi")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func zumbi(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, rest, _ := strings.Cut(string(b), ") ")
	return strings.HasPrefix(rest, "Z")
}

// Uma goroutine solta que dá panic vira linha de log; o daemon segue.
func TestGoSafeNaoDerrubaOProcesso(t *testing.T) {
	var buf syncBuffer
	d := &Daemon{log: slog.New(slog.NewTextHandler(&buf, nil))}
	feito := make(chan struct{})
	d.goSafe("teste", func() { defer close(feito); panic("boom") })
	<-feito
	timer := make(chan struct{})
	d.afterFunc(time.Millisecond, "timer", func() { defer close(timer); panic("boom2") })
	<-timer
	time.Sleep(50 * time.Millisecond)
	out := buf.String()
	for _, quer := range []string{"goroutine falhou", "boom", "onde=teste", "boom2", "onde=timer"} {
		if !strings.Contains(out, quer) {
			t.Errorf("log sem %q:\n%s", quer, out)
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

var _ io.Writer = (*syncBuffer)(nil)
