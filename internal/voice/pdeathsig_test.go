package voice

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alive: o processo existe e não é um zumbi à espera de ser recolhido.
func alive(pid int) bool {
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

// Se o programa morrer sem fechar nada (SIGKILL), o processo do microfone cai
// junto. O próprio binário de teste faz o papel do programa.
func TestProcessDiesWithTheParent(t *testing.T) {
	if os.Getenv("ZAPTERM_VOICE_PARENT") == "1" {
		m := NewMic(silentMic, io.Discard, nil)
		if err := m.Start(); err != nil {
			os.Exit(1)
		}
		fmt.Println("pid", m.p.cmd.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	parent := exec.Command(os.Args[0], "-test.run=^TestProcessDiesWithTheParent$")
	parent.Env = append(os.Environ(), "ZAPTERM_VOICE_PARENT=1")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	pid, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid ")))
	if err != nil || convErr != nil {
		_ = parent.Process.Kill()
		_ = parent.Wait()
		t.Fatalf("o pai de teste não abriu o processo: %q %v %v", line, err, convErr)
	}
	if !alive(pid) {
		t.Error("o processo já tinha morrido com o pai vivo")
	}
	_ = parent.Process.Kill()
	_ = parent.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("o processo sobreviveu ao pai")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
