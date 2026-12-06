package tui

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// vivo: o processo existe e não é um zumbi à espera de ser recolhido.
func vivo(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	_, rest, _ := strings.Cut(string(b), ") ")
	return !strings.HasPrefix(rest, "Z")
}

// Se a TUI morrer sem limpar (SIGKILL, terminal fechado), o gravador cai junto e
// o microfone não fica aberto. O binário de teste faz o papel da TUI.
func TestGravadorMorreComATUI(t *testing.T) {
	if os.Getenv("ZAPTERM_TUI_PAI") == "1" {
		m := &model{active: "x@s.whatsapp.net"}
		if m.startRec() == nil || m.rec == nil || m.rec.cur == nil {
			os.Exit(1)
		}
		fmt.Println("pid", m.rec.cur.cmd.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if _, err := exec.LookPath("gst-launch-1.0"); err != nil {
		t.Skip("sem GStreamer")
	}
	pai := exec.Command(os.Args[0], "-test.run=^TestGravadorMorreComATUI$")
	pai.Env = append(os.Environ(), "ZAPTERM_TUI_PAI=1", "ZAPTERM_REC_SRC=audiotestsrc is-live=true",
		"XDG_CACHE_HOME="+t.TempDir())
	out, err := pai.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := pai.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	pid, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid ")))
	if err != nil || convErr != nil {
		_ = pai.Process.Kill()
		_ = pai.Wait()
		t.Fatalf("a TUI de teste não abriu o gravador: %q %v %v", line, err, convErr)
	}
	if !vivo(pid) {
		t.Error("o gravador já tinha morrido com a TUI viva")
	}
	_ = pai.Process.Kill()
	_ = pai.Wait()
	limite := time.Now().Add(2 * time.Second)
	for vivo(pid) {
		if time.Now().After(limite) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("o gravador sobreviveu à TUI")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type enviosFalsos struct {
	mu   sync.Mutex
	msgs []tea.Msg
}

func (e *enviosFalsos) Send(m tea.Msg) { e.mu.Lock(); e.msgs = append(e.msgs, m); e.mu.Unlock() }

// O terminal some (SIGHUP): a TUI sai pelo caminho normal e limpa player e gravador.
func TestSighupSaiDaTUI(t *testing.T) {
	p := &enviosFalsos{}
	stop := quitOnHangup(p)
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	limite := time.Now().Add(2 * time.Second)
	for {
		p.mu.Lock()
		n := len(p.msgs)
		var msg tea.Msg
		if n > 0 {
			msg = p.msgs[0]
		}
		p.mu.Unlock()
		if n > 0 {
			if _, ok := msg.(tea.QuitMsg); !ok {
				t.Fatalf("mandou %T, quer tea.QuitMsg", msg)
			}
			return
		}
		if time.Now().After(limite) {
			t.Fatal("o SIGHUP não virou tea.Quit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
