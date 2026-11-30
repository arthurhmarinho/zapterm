package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
)

// solto roda os comandos como o programa faria: todos ao mesmo tempo, com as
// respostas chegando ao Update quando chegarem.
type solto struct {
	m   *model
	msg chan tea.Msg
}

func novoSolto(m *model) *solto { return &solto{m, make(chan tea.Msg, 1000)} }

func (s *solto) roda(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				s.roda(c)
			}
			return
		}
		if seq, ok := sequencia(msg); ok {
			for _, c := range seq {
				s.roda(c)
			}
			return
		}
		if msg != nil {
			s.msg <- msg
		}
	}()
}

// ate processa respostas até cond valer.
func (s *solto) ate(t *testing.T, o string, cond func() bool) {
	t.Helper()
	fim := time.After(10 * time.Second)
	for !cond() {
		select {
		case msg := <-s.msg:
			_, cmd := s.m.Update(msg)
			s.roda(cmd)
		case <-fim:
			t.Fatal(o)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func texto(chat, s string) outbox.Item {
	return outbox.Item{Kind: "text", Label: s, Req: ipc.Request{Op: ipc.OpSend, Chat: chat, Text: s}}
}

func TestCinquentaTextosEmOrdem(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	d.mudo = true
	d.responde(func(r ipc.Request) error { time.Sleep(time.Duration(len(r.Text)%3) * time.Millisecond); return nil })
	m := tuiNova(t, d)
	s := novoSolto(m)
	var quer []string
	for i := range 50 {
		v := fmt.Sprintf("texto %d%s", i, strings.Repeat("x", i%4))
		quer = append(quer, v)
		digitar(m, v)
		s.roda(enter(m))
	}
	s.ate(t, "não saíram", func() bool { return len(m.out) == 0 })
	if !slices.Equal(d.ordem, quer) {
		t.Fatalf("%v", d.ordem)
	}
}

func TestFilasNaoSeSeguram(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	d.mudo = true
	solta := make(chan struct{})
	d.responde(func(r ipc.Request) error {
		if r.Op == ipc.OpSendFile || r.Text == "preso" {
			<-solta
		}
		return nil
	})
	m := tuiNova(t, d)
	s := novoSolto(m)
	manda := func(it outbox.Item) {
		cmd, ok := m.queue(it)
		if !ok {
			t.Fatal(m.flash)
		}
		s.roda(cmd)
	}
	arquivo := func(n string) outbox.Item { return fileItem(anaChat, attachment{path: "/x/" + n, name: n}, "") }
	manda(arquivo("1.pdf")) // upload lento
	manda(arquivo("2.pdf"))
	manda(texto(anaChat, "depois do arquivo"))
	manda(texto(gChat, "preso")) // a conversa B parada
	manda(texto(gChat, "espera a vez"))
	manda(texto(anaChat, "outro"))
	s.ate(t, "o upload ou a outra conversa segurou o texto", func() bool { return len(d.ordem2()) == 2 })
	if got := d.ordem2(); !slices.Equal(got, []string{"depois do arquivo", "outro"}) {
		t.Fatalf("%v", got)
	}
	if n := len(d.pedidos(ipc.OpSendFile)); n != 1 {
		t.Fatalf("os arquivos não fizeram fila: %d", n)
	}
	close(solta)
	s.ate(t, "ficou preso", func() bool { return len(m.out) == 0 })
}

// A falha marca o item e o próximo segue.
func TestFalhaNaoTravaAFila(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	d.mudo = true
	d.responde(func(r ipc.Request) error {
		time.Sleep(2 * time.Millisecond)
		if r.Text == "2" {
			return errors.New("não deu")
		}
		return nil
	})
	m := tuiNova(t, d)
	s := novoSolto(m)
	for _, v := range []string{"1", "2", "3"} {
		digitar(m, v)
		s.roda(enter(m))
	}
	s.ate(t, "travou", func() bool { return len(m.out) == 1 && m.out[0].State == outbox.Failed })
	if got := d.ordem2(); !slices.Equal(got, []string{"1", "3"}) {
		t.Fatalf("%v", got)
	}
}

func (d *daemonFalso) ordem2() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(d.ordem), func(s string) bool { return s == "" })
}
