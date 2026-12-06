package wa

import (
	"runtime/debug"
	"time"
)

// safely roda fn e transforma um panic em linha de log: uma goroutine solta do
// daemon (notificação, timer, evento de sessão) não pode derrubar o processo
// inteiro, com a sessão e as conversas junto. Os pedidos da TUI e os eventos do
// whatsmeow já têm o próprio recover.
func (d *Daemon) safely(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			d.log.Error("goroutine falhou", "onde", name, "panic", r, "pilha", string(debug.Stack()))
		}
	}()
	fn()
}

// goSafe é "go fn()" com safely.
func (d *Daemon) goSafe(name string, fn func()) { go d.safely(name, fn) }

// afterFunc é time.AfterFunc com safely.
func (d *Daemon) afterFunc(wait time.Duration, name string, fn func()) *time.Timer {
	return time.AfterFunc(wait, func() { d.safely(name, fn) })
}
