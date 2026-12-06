package tui

import (
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"syscall"

	tea "charm.land/bubbletea/v2"
)

// startOwned inicia um processo filho que o kernel derruba (SIGKILL) se a TUI
// morrer sem limpar: sem isso, um kill -9 ou o fechamento do terminal deixa o
// gravador com o microfone aberto. Setpgid: o Ctrl+C do terminal chega só a nós.
//
// O Pdeathsig dispara quando morre a thread que criou o filho, não o processo:
// a goroutine que o inicia fica presa à thread até o filho acabar. Por isso quem
// espera o fim do processo chama o wait devolvido, não cmd.Wait.
func startOwned(cmd *exec.Cmd) (wait func() error, err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	started := make(chan error, 1)
	release := make(chan struct{})
	go func() {
		// Sem UnlockOSThread: a thread é descartada junto com a goroutine.
		runtime.LockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		<-release
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	var once sync.Once
	return func() error {
		err := cmd.Wait()
		once.Do(func() { close(release) })
		return err
	}, nil
}

// quitOnHangup manda tea.Quit quando o terminal some (SIGHUP): o Run então
// segue o caminho de sempre e para player e gravador. stop desliga o aviso.
func quitOnHangup(p interface{ Send(tea.Msg) }) (stop func()) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sig:
				p.Send(tea.Quit())
			case <-done:
				return
			}
		}
	}()
	return func() { signal.Stop(sig); close(done) }
}
