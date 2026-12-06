package wa

import (
	"os/exec"
	"runtime"
	"syscall"
)

// runOwned roda run (cmd.Run, cmd.Output...) de modo que o kernel derrube o
// processo filho (SIGKILL) se o daemon morrer sem limpar: sem isso, um kill -9
// no daemon deixa o whisper ou o gst-launch rodando, gastando CPU por minutos.
//
// O Pdeathsig dispara quando morre a thread que criou o filho, não o processo:
// a goroutine fica presa a ela até o filho acabar. Sem UnlockOSThread, a thread
// é descartada junto com a goroutine. (Mesmo padrão de internal/voice/audio.go.)
func runOwned(cmd *exec.Cmd, run func() error) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		done <- run()
	}()
	return <-done
}

// combinedOwned é cmd.CombinedOutput com runOwned.
func combinedOwned(cmd *exec.Cmd) (out []byte, err error) {
	err = runOwned(cmd, func() error { var e error; out, e = cmd.CombinedOutput(); return e })
	return out, err
}

// outputOwned é cmd.Output com runOwned.
func outputOwned(cmd *exec.Cmd) (out []byte, err error) {
	err = runOwned(cmd, func() error { var e error; out, e = cmd.Output(); return e })
	return out, err
}
