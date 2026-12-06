package wa

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/config"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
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

func esperarMorrer(t *testing.T, pid int, prazo time.Duration) {
	t.Helper()
	limite := time.Now().Add(prazo)
	for vivo(pid) {
		if time.Now().After(limite) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("o processo %d sobreviveu", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// wavCurto: meio segundo de silêncio em WAV 16 kHz mono (o gst-launch decodifica).
func wavCurto() []byte {
	const n = 8000
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+n*2))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(16000), uint32(32000), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(n*2))
	b.Write(make([]byte, n*2))
	return b.Bytes()
}

// whisperFalso é um "whisper-cli" que só dorme 30 s; grava o PID ao começar.
func whisperFalso(t *testing.T) (cmd, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	pidFile = filepath.Join(dir, "pid")
	cmd = filepath.Join(dir, "whisper-cli")
	script := fmt.Sprintf("#!/bin/sh\necho $$ > %s\nexec sleep 30\n", pidFile)
	if err := os.WriteFile(cmd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cmd, pidFile
}

func lerPID(t *testing.T, pidFile string) int {
	t.Helper()
	limite := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return pid
			}
		}
		if time.Now().After(limite) {
			t.Fatal("o whisper falso não começou")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Cancelar a transcrição (o daemon encerrando) mata o whisper e apaga a pasta
// temporária dele; antes o programa seguia rodando e a pasta ficava no /tmp.
func TestCancelarATranscricaoMataOWhisperELimpa(t *testing.T) {
	if _, err := exec.LookPath("gst-launch-1.0"); err != nil {
		t.Skip("sem GStreamer")
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("ZAPTERM_CACHE_DIR", t.TempDir())
	t.Setenv("ZAPTERM_DATA_DIR", t.TempDir())
	d, _ := daemonComGrupo(t)
	cmd, pidFile := whisperFalso(t)
	modelo := filepath.Join(t.TempDir(), "ggml-x.bin")
	if err := os.WriteFile(modelo, []byte("modelo"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.cfg.Transcription = config.Transcription{Command: cmd, Model: modelo}
	chat := grupoJID.String()
	if _, err := d.st.SaveMessage(ipc.Message{ID: "a1", Chat: chat, Sender: anaJID, TS: 1000, Kind: "audio", Text: "[áudio 0:01]"},
		[]byte{1}, true, false); err != nil {
		t.Fatal(err)
	}
	base, err := mediaBase("a1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base+".wav", wavCurto(), 0o600); err != nil {
		t.Fatal(err)
	}

	// O contexto do pedido vem do Run, como em handle.
	d.runCtx, d.stop = context.WithCancel(context.Background())
	fim := make(chan error, 1)
	go func() {
		_, err := d.handle(1, ipc.Request{Op: ipc.OpTranscribe, Chat: chat, Msg: "a1"})
		fim <- err
	}()
	select {
	case err := <-fim:
		t.Fatalf("a transcrição acabou antes de o whisper começar: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	pid := lerPID(t, pidFile)
	if !vivo(pid) {
		t.Fatal("o whisper já tinha morrido")
	}
	if dirs, _ := filepath.Glob(filepath.Join(tmp, "zapterm-whisper-*")); len(dirs) != 1 {
		t.Fatalf("pasta temporária: %v", dirs)
	}
	d.stop() // o daemon encerrando
	select {
	case err := <-fim:
		if err == nil {
			t.Fatal("a transcrição cancelada devolveu sucesso")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a transcrição não parou com o cancelamento")
	}
	esperarMorrer(t, pid, 2*time.Second)
	if dirs, _ := filepath.Glob(filepath.Join(tmp, "zapterm-whisper-*")); len(dirs) != 0 {
		t.Fatalf("a pasta temporária ficou: %v", dirs)
	}
}

// Se o próprio daemon morrer (SIGKILL), o kernel derruba o processo filho. O
// binário de teste faz o papel do daemon.
func TestFilhoDoDaemonMorreComOPai(t *testing.T) {
	if os.Getenv("ZAPTERM_WA_PAI") == "1" {
		c := exec.Command("sleep", "30")
		go func() { _ = runOwned(c, c.Run) }()
		for c.Process == nil {
			time.Sleep(5 * time.Millisecond)
		}
		fmt.Println("pid", c.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	pai := exec.Command(os.Args[0], "-test.run=^TestFilhoDoDaemonMorreComOPai$")
	pai.Env = append(os.Environ(), "ZAPTERM_WA_PAI=1")
	out, err := pai.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := pai.Start(); err != nil {
		t.Fatal(err)
	}
	var line string
	buf := make([]byte, 64)
	n, _ := out.Read(buf)
	line = string(buf[:n])
	pid, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(strings.SplitN(line, "\n", 2)[0], "pid ")))
	if convErr != nil {
		_ = pai.Process.Kill()
		_ = pai.Wait()
		t.Fatalf("o pai de teste não abriu o processo: %q", line)
	}
	if !vivo(pid) {
		t.Error("o filho já tinha morrido com o pai vivo")
	}
	_ = pai.Process.Kill()
	_ = pai.Wait()
	esperarMorrer(t, pid, 2*time.Second)
}
