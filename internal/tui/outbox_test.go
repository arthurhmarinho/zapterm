package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// comContaDemo põe a conta do modo demonstração no modelo: sem conta
// conhecida nada se manda.
func comContaDemo(t *testing.T, m *model) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	m.Update(m.loadStatus()())
}

const (
	anaChat = "ana@s.whatsapp.net"
	gChat   = "g@g.us"
)

// daemonFalso responde os envios como o teste mandar, e guarda o que "saiu".
type daemonFalso struct {
	t    *testing.T
	srv  *ipc.Server
	sock string

	mu    sync.Mutex
	reqs  []ipc.Request
	saiu  map[string]ipc.Message // ID → mensagem
	ordem []string
	envia func(ipc.Request) error // nil = aceita
	mudo  bool                    // não manda EvMessage
}

func novoDaemonFalso(t *testing.T) *daemonFalso {
	t.Helper()
	d := &daemonFalso{t: t, sock: filepath.Join(t.TempDir(), "f.sock"), saiu: map[string]ipc.Message{}}
	d.sobe()
	return d
}

func (d *daemonFalso) sobe() {
	srv, err := ipc.Listen(d.sock, d.handle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		d.t.Fatal(err)
	}
	d.srv = srv
	go srv.Serve()
	d.t.Cleanup(func() { srv.Close() })
}

func (d *daemonFalso) handle(_ uint64, req ipc.Request) (any, error) {
	d.mu.Lock()
	envia := d.envia
	d.reqs = append(d.reqs, req)
	d.mu.Unlock()
	switch {
	case req.Op == ipc.OpSentCheck:
		d.mu.Lock()
		defer d.mu.Unlock()
		out := []string{}
		for _, id := range req.Options {
			if _, ok := d.saiu[id]; ok {
				out = append(out, id)
			}
		}
		return out, nil
	case req.Op == ipc.OpEdit:
		if envia != nil {
			return nil, envia(req)
		}
		return nil, nil
	case !ipc.TakesMsgID(req.Op):
		return nil, nil
	}
	if envia != nil {
		if err := envia(req); err != nil {
			return nil, err
		}
	}
	return d.entrega(req), nil
}

// entrega grava a mensagem como enviada (uma vez por ID).
func (d *daemonFalso) entrega(req ipc.Request) ipc.Message {
	d.mu.Lock()
	defer d.mu.Unlock()
	if m, ok := d.saiu[req.MsgID]; ok {
		return m
	}
	m := ipc.Message{ID: req.MsgID, Chat: req.Chat, FromMe: true, TS: time.Now().UnixMilli(), Kind: "text", Text: req.Text, Status: 1}
	d.saiu[req.MsgID] = m
	d.ordem = append(d.ordem, req.Text)
	if !d.mudo {
		d.srv.Broadcast(ipc.EvMessage, m)
	}
	return m
}

func (d *daemonFalso) responde(f func(ipc.Request) error) {
	d.mu.Lock()
	d.envia = f
	d.mu.Unlock()
}

func (d *daemonFalso) pedidos(op string) (out []ipc.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.reqs {
		if r.Op == op {
			out = append(out, r)
		}
	}
	return
}

// tuiNova abre uma TUI no daemon falso, na conversa com a Ana.
func tuiNova(t *testing.T, d *daemonFalso) *model {
	t.Helper()
	cli, err := ipc.Dial(d.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	m := newModel(cli)
	m.imgs.enabled = false
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.Update(chatsMsg{chats: []ipc.Chat{
		{JID: anaChat, Name: "Ana", Kind: "dm", LastTS: 2, LastStatus: -1},
		{JID: gChat, Name: "Grupo", Kind: "group", IsGroup: true, LastTS: 1, LastStatus: -1},
	}})
	_, cmd := m.Update(statusMsg{State: "online", Me: "5511@s.whatsapp.net", Name: "Eu"})
	rodar(m, cmd)
	vai(m, anaChat)
	return m
}

func vai(m *model, jid string) {
	c, _ := m.chatByJID(jid)
	rodar(m, m.open(c))
	m.Update(msgsMsg{chat: jid})
}

func tecla(m *model, k tea.KeyPressMsg) tea.Cmd { _, cmd := m.Update(k); return cmd }

func enter(m *model) tea.Cmd { return tecla(m, tea.KeyPressMsg{Code: tea.KeyEnter}) }

func alt(m *model, r rune) tea.Cmd { return tecla(m, tea.KeyPressMsg{Code: r, Mod: tea.ModAlt}) }

// eventos entrega os eventos que chegaram do daemon.
func eventos(m *model, espera time.Duration) {
	for {
		select {
		case f, ok := <-m.cli.Events():
			if !ok {
				return
			}
			rodar(m, m.onEvent(f))
		case <-time.After(espera):
			return
		}
	}
}

func ids(m *model) (out []string) {
	for _, x := range m.msgs {
		out = append(out, x.ID)
	}
	return
}

func noDisco(t *testing.T) []outbox.Item {
	t.Helper()
	l, err := outbox.Load("5511")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func dados(t *testing.T) { t.Helper(); t.Setenv("XDG_DATA_HOME", t.TempDir()) }

func TestBolhaLocalViraAMensagem(t *testing.T) {
	for _, mudo := range []bool{false, true} {
		dados(t)
		d := novoDaemonFalso(t)
		d.mudo = mudo
		m := tuiNova(t, d)
		digitar(m, "oi ana")
		cmd := enter(m)
		if m.input.Value() != "" || len(m.msgs) != 1 || !isLocal(m.msgs[0]) || len(noDisco(t)) != 1 {
			t.Fatalf("campo %q, msgs %+v", m.input.Value(), m.msgs)
		}
		if s := tela(m); !strings.Contains(s, "oi ana") || !strings.Contains(s, "enviando…") {
			t.Fatalf("tela:\n%s", s)
		}
		local := m.msgs[0].ID
		rodar(m, cmd)
		eventos(m, 50*time.Millisecond)
		if len(m.msgs) != 1 || isLocal(m.msgs[0]) || m.msgs[0].ID != local || len(noDisco(t)) != 0 || len(m.out) != 0 {
			t.Fatalf("mudo %v: %+v %+v", mudo, m.msgs, noDisco(t))
		}
		if f, _ := paths.Outbox("5511"); f != "" {
			if _, err := os.Stat(f); err == nil {
				t.Fatal("o arquivo ficou")
			}
		}
	}
}

func TestSemGravarOCampoFica(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	digitar(m, "importante")
	m.mentioned = map[string]string{"@Bia": "b@lid"}
	dir, _ := paths.DataDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if os.Getuid() == 0 {
		t.Skip("root ignora permissões")
	}
	rodar(m, enter(m))
	if m.input.Value() != "importante" || len(m.mentioned) != 1 || m.flash == "" || len(d.pedidos(ipc.OpSend)) != 0 || len(m.msgs) != 0 {
		t.Fatalf("%q %q", m.input.Value(), m.flash)
	}
	// Sem conta conhecida também não.
	os.Chmod(dir, 0o700)
	m.me = ""
	rodar(m, enter(m))
	if m.input.Value() != "importante" || len(d.pedidos(ipc.OpSend)) != 0 {
		t.Fatalf("%q", m.input.Value())
	}
}

func TestFalhaTentaDeNovoComOMesmoID(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	d.responde(func(ipc.Request) error { return errors.New("recusado pelo servidor") })
	digitar(m, "oi")
	cmd := enter(m)
	// Troca de conversa antes do erro e já escreve lá.
	vai(m, gChat)
	digitar(m, "texto novo")
	rodar(m, cmd)
	if m.input.Value() != "texto novo" || len(m.msgs) != 0 || !strings.Contains(m.flash, "Ana") {
		t.Fatalf("%q %q %+v", m.input.Value(), m.flash, m.msgs)
	}
	if s := tela(m); !strings.Contains(s, "1 mensagem não enviada") {
		t.Fatalf("a lista não diz:\n%s", s)
	}
	m.input.Reset()
	vai(m, anaChat)
	if s := tela(m); !strings.Contains(s, "não enviada: recusado pelo servidor") || !strings.Contains(s, "alt+k descarta") {
		t.Fatalf("bolha:\n%s", s)
	}
	// Nada que dependa de uma mensagem de verdade vale nela.
	for _, k := range []tea.KeyPressMsg{{Code: 'r', Mod: tea.ModCtrl}, {Code: 'e', Mod: tea.ModCtrl}, {Code: 's', Mod: tea.ModAlt},
		{Code: 'e', Mod: tea.ModAlt}, {Code: 'o', Mod: tea.ModCtrl}} {
		rodar(m, tecla(m, k))
	}
	if m.replyTo != nil || m.reacting || m.editing != nil {
		t.Fatal("agiu sobre a bolha local")
	}
	d.responde(nil)
	rodar(m, enter(m))
	eventos(m, 50*time.Millisecond)
	p := d.pedidos(ipc.OpSend)
	if len(p) != 2 || p[0].MsgID != p[1].MsgID || !ipc.ValidMsgID(p[0].MsgID) {
		t.Fatalf("%+v", p)
	}
	if len(m.msgs) != 1 || isLocal(m.msgs[0]) || len(noDisco(t)) != 0 {
		t.Fatalf("%+v", m.msgs)
	}
}

// O envio deu certo mas a resposta se perdeu: fica em dúvida e não duplica.
func TestDuvidaNaoReenviaSozinha(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	d.mudo = true
	m := tuiNova(t, d)
	d.responde(func(r ipc.Request) error {
		d.entrega(r)
		return errors.New(ipc.UnconfirmedPrefix + "demorou")
	})
	digitar(m, "oi")
	rodar(m, enter(m))
	if s := tela(m); !strings.Contains(s, "não confirmada: demorou") {
		t.Fatalf("%s", s)
	}
	if n := len(d.pedidos(ipc.OpSend)); n != 1 {
		t.Fatalf("reenviou: %d", n)
	}
	// Tentar de novo: o daemon já tem, não manda outra.
	d.responde(nil)
	rodar(m, enter(m))
	if len(d.ordem) != 1 || len(m.msgs) != 1 || isLocal(m.msgs[0]) || len(noDisco(t)) != 0 {
		t.Fatalf("%v %+v", d.ordem, m.msgs)
	}
	// O evento atrasado não repete.
	d.srv.Broadcast(ipc.EvMessage, m.msgs[0])
	eventos(m, 50*time.Millisecond)
	if len(m.msgs) != 1 {
		t.Fatalf("%v", ids(m))
	}
}

func TestDaemonCaiNoMeio(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	recebeu := make(chan struct{})
	d.responde(func(ipc.Request) error { close(recebeu); select {} })
	digitar(m, "oi")
	cmd := enter(m)
	fim := make(chan tea.Msg, 1)
	go func() { fim <- primeira(cmd) }()
	<-recebeu
	m.cli.Close()
	rodarMsg(m, <-fim)
	if len(m.out) != 1 || m.out[0].State != outbox.Unknown {
		t.Fatalf("%+v", m.out)
	}
	// Conexão fechada: também fica guardado.
	d.responde(nil)
	digitar(m, "segundo")
	rodar(m, enter(m))
	if len(m.out) != 2 || m.out[1].State != outbox.Unknown || len(noDisco(t)) != 2 {
		t.Fatalf("%+v", m.out)
	}
	// Reconectou: confere, não reenvia; o que saiu some.
	d.entrega(m.out[0].Req)
	cli, err := ipc.Dial(d.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	antes := len(d.pedidos(ipc.OpSend))
	m.Update(reconnectMsg{cli: cli})
	rodar(m, m.reloadAll())
	if len(m.out) != 1 || m.out[0].Label != "segundo" || len(d.pedidos(ipc.OpSend)) != antes {
		t.Fatalf("%+v", m.out)
	}
}

// primeira roda o comando (achando o envio dentro do lote).
func primeira(cmd tea.Cmd) tea.Msg {
	ch := make(chan tea.Msg, 8)
	var abre func(tea.Cmd)
	abre = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, x := range b {
					abre(x)
				}
				return
			}
			if seq, ok := sequencia(msg); ok {
				for _, x := range seq {
					abre(x)
				}
				return
			}
			if _, ok := msg.(outDoneMsg); ok {
				ch <- msg
			}
		}()
	}
	abre(cmd)
	return <-ch
}

func TestFecharEReabrir(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	digitar(m, "falhou antes")
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	rodar(m, enter(m))
	digitar(m, "indo")
	enter(m) // fechou sem a resposta
	digitar(m, "já saiu")
	enter(m)
	// Só estas TUIs morrem de mentira: o dono dos itens deixa de existir.
	for _, it := range noDisco(t) {
		it.Owner = "999999999:1"
		_ = outbox.Put("5511", it)
	}
	d.responde(nil)
	var saiu ipc.Request
	for _, it := range noDisco(t) {
		if it.Label == "já saiu" {
			saiu = it.Req
		}
	}
	d.entrega(saiu)
	antes := len(d.pedidos(ipc.OpSend))
	m2 := tuiNova(t, d)
	if len(m2.out) != 2 || m2.out[0].State != outbox.Failed || m2.out[1].State != outbox.Unknown || m2.out[1].Label != "indo" {
		t.Fatalf("%+v", m2.out)
	}
	if len(d.pedidos(ipc.OpSend)) != antes {
		t.Fatal("reenviou ao abrir")
	}
	if len(noDisco(t)) != 2 {
		t.Fatalf("%+v", noDisco(t))
	}
	// Descartar pergunta antes.
	m2.setSel(1)
	rodar(m2, alt(m2, 'k'))
	if m2.popup == nil || m2.popup.sel != 1 {
		t.Fatalf("%+v", m2.popup)
	}
	rodar(m2, m2.keyPopup("enter"))
	if len(m2.out) != 2 {
		t.Fatal("cancelar descartou")
	}
	rodar(m2, alt(m2, 'k'))
	rodar(m2, m2.keyPopup("1"))
	if len(m2.out) != 1 || len(noDisco(t)) != 1 {
		t.Fatalf("%+v", m2.out)
	}
}

func TestEditarONaoEnviado(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	vai(m, gChat)
	resposta := ipc.Message{ID: "q", Chat: gChat, Sender: "bia@s", SenderName: "Bia", TS: 5, Kind: "text", Text: "quando?"}
	m.Update(msgsMsg{chat: gChat, msgs: []ipc.Message{resposta}})
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	rodar(m, tecla(m, tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}))
	digitar(m, "@Bia amanhã")
	m.mentioned = map[string]string{"@Bia": "123@lid"}
	m.mention.open = false
	rodar(m, enter(m))
	p := d.pedidos(ipc.OpSend)
	if len(p) != 1 || p[0].ReplyTo != "q" || !slices.Equal(p[0].Mentions, []string{"123@lid"}) || p[0].Text != "@123 amanhã" {
		t.Fatalf("%+v", p)
	}
	if l := m.msgs[len(m.msgs)-1]; l.Quote == nil || l.Quote.Text != "quando?" || l.Text != "@Bia amanhã" {
		t.Fatalf("%+v", l)
	}
	// Campo ocupado: não sobrescreve.
	digitar(m, "outra coisa")
	rodar(m, alt(m, 'j'))
	if m.input.Value() != "outra coisa" || len(m.out) != 1 || !strings.Contains(m.flash, "ocupado") {
		t.Fatalf("%q %q", m.input.Value(), m.flash)
	}
	m.input.Reset()
	rodar(m, alt(m, 'j'))
	if m.input.Value() != "@Bia amanhã" || m.replyTo == nil || m.replyTo.ID != "q" || m.mentioned["@Bia"] != "123@lid" || len(noDisco(t)) != 0 {
		t.Fatalf("%q %+v %v", m.input.Value(), m.replyTo, m.mentioned)
	}
	// Menções e citação sobrevivem a fechar e reabrir.
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	rodar(m, enter(m))
	it := noDisco(t)[0]
	it.Owner = ""
	_ = outbox.Put("5511", it)
	m2 := tuiNova(t, d)
	vai(m2, gChat)
	d.responde(nil)
	rodar(m2, enter(m2))
	p = d.pedidos(ipc.OpSend)
	u := p[len(p)-1]
	if u.ReplyTo != "q" || !slices.Equal(u.Mentions, []string{"123@lid"}) || u.MsgID != it.Req.MsgID {
		t.Fatalf("%+v", u)
	}
}

func TestDuasTUIs(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	a, b := tuiNova(t, d), tuiNova(t, d)
	digitar(a, "da a")
	cmdA := enter(a)
	digitar(b, "da b")
	cmdB := enter(b)
	if len(noDisco(t)) != 2 {
		t.Fatalf("uma apagou a outra: %+v", noDisco(t))
	}
	rodar(a, cmdA)
	if l := noDisco(t); len(l) != 1 || l[0].Label != "da b" {
		t.Fatalf("%+v", l)
	}
	rodar(b, cmdB)
	eventos(a, 50*time.Millisecond)
	eventos(b, 50*time.Millisecond)
	for _, m := range []*model{a, b} {
		if len(m.msgs) != 2 || len(m.out) != 0 || slices.ContainsFunc(m.msgs, isLocal) {
			t.Fatalf("%+v", m.msgs)
		}
	}
	// O que é de uma TUI viva não aparece na outra como "em dúvida".
	outro := outbox.Item{ID: ipc.NewMsgID(), Req: ipc.Request{Op: ipc.OpSend, Chat: anaChat}, State: outbox.Sending, Owner: donoVivo(t)}
	_ = outbox.Put("5511", outro)
	if c := tuiNova(t, d); len(c.out) != 0 {
		t.Fatalf("%+v", c.out)
	}
}

// donoVivo: o dono de outro processo que existe (o pai deste).
func donoVivo(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", os.Getppid()))
	if err != nil {
		t.Skip("sem /proc")
	}
	_, rest, _ := strings.Cut(string(b), ") ")
	return fmt.Sprintf("%d:%s", os.Getppid(), strings.Fields(rest)[19])
}

func TestAudioVaiParaOndeComecou(t *testing.T) {
	for _, revisa := range []bool{false, true} {
		dados(t)
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		d := novoDaemonFalso(t)
		m := tuiNova(t, d)
		m.Update(msgsMsg{chat: anaChat, msgs: []ipc.Message{{ID: "q", Chat: anaChat, SenderName: "Ana", TS: 5, Kind: "text", Text: "manda áudio"}}})
		// Uma gravação em andamento, sem microfone.
		base, _ := paths.CacheDir()
		_ = os.MkdirAll(filepath.Join(base, "rec"), 0o700)
		f := filepath.Join(base, "rec", "x.ogg")
		_ = os.WriteFile(f, []byte("ogg"), 0o600)
		resp := m.msgs[0]
		m.rec = &recording{recTo: recTo{chat: anaChat, name: "Ana", reply: &resp}}
		to := m.rec.recTo
		vai(m, gChat)
		if s := tela(m); !strings.Contains(s, "para Ana") || !strings.Contains(s, "resposta") {
			t.Fatalf("a barra não diz o destino:\n%s", s)
		}
		m.rec = nil
		if revisa {
			m.recReview = &recReview{recTo: to, path: f, seconds: 3}
			if s := tela(m); !strings.Contains(s, "para Ana") {
				t.Fatalf("a revisão não diz o destino:\n%s", s)
			}
			rodar(m, enter(m))
		} else {
			_, cmd := m.Update(recDoneMsg{recTo: to, path: f, seconds: 3, send: true})
			rodar(m, cmd)
		}
		p := d.pedidos(ipc.OpSendAudio)
		if len(p) != 1 || p[0].Chat != anaChat || p[0].ReplyTo != "q" {
			t.Fatalf("revisa %v: %+v", revisa, p)
		}
		if _, err := os.Stat(f); err == nil {
			t.Fatal("a gravação confirmada ficou no disco")
		}
	}
}

// Começar a gravar leva a resposta junto; descartar a devolve.
func TestGravacaoFixaOInicio(t *testing.T) {
	dados(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "gst-launch-1.0"), []byte("#!/bin/sh\nfor a; do case $a in location=*) echo x > \"${a#location=}\";; esac; done\nexec sleep 30\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("ZAPTERM_REC_SRC", "falso")
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	resp := ipc.Message{ID: "q", Chat: anaChat, SenderName: "Ana", TS: 5, Kind: "text", Text: "oi"}
	m.replyTo = &resp
	tecla(m, tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if m.rec == nil || m.rec.chat != anaChat || m.rec.reply == nil || m.replyTo != nil {
		t.Fatalf("%+v %s", m.rec, m.flash)
	}
	vai(m, gChat)
	cmd := tecla(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	go func() { _ = cmd }()
	if m.rec != nil {
		t.Fatal("continua gravando")
	}
	vai(m, anaChat)
	if m.replyTo == nil || m.replyTo.ID != "q" {
		t.Fatal("a resposta se perdeu")
	}
	if msg, ok := m.rec, true; ok && msg != nil {
		t.Fatal("gravando")
	}
	rodar(m, cmd)
}

func TestTemporariosSoSaemNaConfirmacao(t *testing.T) {
	dados(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	base, _ := paths.CacheDir()
	dir := filepath.Join(base, "paste")
	_ = os.MkdirAll(dir, 0o700)
	colado := filepath.Join(dir, "1.png")
	prev := filepath.Join(dir, "1.preview.png")
	meu := filepath.Join(t.TempDir(), "meu.pdf")
	for _, f := range []string{colado, prev, meu} {
		_ = os.WriteFile(f, []byte("conteúdo secreto"), 0o600)
	}
	existe := func(f string) bool { _, err := os.Stat(f); return err == nil }
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	m.attach = &attachment{path: colado, preview: prev, image: true, name: "print colado", once: true}
	digitar(m, "só uma vez")
	rodar(m, enter(m))
	if len(m.out) != 1 || !existe(colado) {
		t.Fatal("apagou antes de confirmar")
	}
	f, _ := paths.Outbox("5511")
	if b, _ := os.ReadFile(f); strings.Contains(string(b), "conteúdo secreto") || !strings.Contains(string(b), colado) {
		t.Fatalf("%s", b)
	}
	// Editar devolve o anexo e não apaga nada.
	rodar(m, alt(m, 'j'))
	if m.attach == nil || m.attach.path != colado || !m.attach.once || !existe(colado) || len(m.out) != 0 || m.input.Value() != "só uma vez" {
		// a imagem do teste não decodifica: volta como arquivo, mas volta
		t.Fatalf("%+v %q %q", m.attach, m.input.Value(), m.flash)
	}
	m.attach.preview = prev
	d.responde(nil)
	rodar(m, enter(m))
	eventos(m, 30*time.Millisecond)
	if existe(colado) || existe(prev) {
		t.Fatal("o colado ficou depois de confirmar")
	}
	// Arquivo seu nunca é apagado; descartar também limpa o temporário.
	m.attach = &attachment{path: meu, name: "meu.pdf"}
	rodar(m, enter(m))
	eventos(m, 30*time.Millisecond)
	if !existe(meu) {
		t.Fatal("apagou o arquivo da pessoa")
	}
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	_ = os.WriteFile(colado, []byte("x"), 0o600)
	m.attach = &attachment{path: colado, name: "print colado"}
	rodar(m, enter(m))
	rodar(m, alt(m, 'k'))
	rodar(m, m.keyPopup("1"))
	if existe(colado) {
		t.Fatal("descartar não limpou")
	}
}

func TestVariosAnexosFalhaNoSegundo(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	dir := t.TempDir()
	var as []attachment
	for i := range 3 {
		p := filepath.Join(dir, fmt.Sprintf("%d.pdf", i))
		_ = os.WriteFile(p, []byte("x"), 0o600)
		as = append(as, attachment{path: p, name: filepath.Base(p)})
	}
	d.responde(func(r ipc.Request) error {
		if strings.HasSuffix(r.Path, "1.pdf") {
			return errors.New("não deu")
		}
		return nil
	})
	first := as[0]
	first.more = as[1:]
	m.attach = &first
	digitar(m, "legenda")
	rodar(m, enter(m))
	eventos(m, 50*time.Millisecond)
	if len(m.out) != 1 || !strings.HasSuffix(m.out[0].Req.Path, "1.pdf") || len(noDisco(t)) != 1 {
		t.Fatalf("%+v", m.out)
	}
	p := d.pedidos(ipc.OpSendFile)
	if len(p) != 3 || p[0].Text != "legenda" || p[1].Text != "" || p[0].MsgID == p[1].MsgID {
		t.Fatalf("%+v", p)
	}
	d.responde(nil)
	rodar(m, enter(m))
	eventos(m, 50*time.Millisecond)
	if n := len(d.pedidos(ipc.OpSendFile)); n != 4 || len(m.out) != 0 || len(d.saiu) != 3 {
		t.Fatalf("%d pedidos, %+v", n, m.out)
	}
}

func TestAlbumParcial(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	dir := t.TempDir()
	var as []attachment
	for i := range 3 {
		p := filepath.Join(dir, fmt.Sprintf("%d.mp4", i))
		_ = os.WriteFile(p, []byte("x"), 0o600)
		as = append(as, attachment{path: p, name: filepath.Base(p)})
	}
	d.responde(func(r ipc.Request) error { return errors.New("1.mp4: não deu") })
	first := as[0]
	first.more = as[1:]
	m.attach = &first
	digitar(m, "férias")
	rodar(m, enter(m))
	it := m.out[0]
	if it.Req.Op != ipc.OpSendAlbum || len(it.Req.MsgIDs) != 3 || it.Req.MsgID == "" {
		t.Fatalf("%+v", it.Req)
	}
	// O primeiro saiu.
	rodar(m, evento(m, ipc.EvMessage, ipc.Message{ID: it.Req.MsgIDs[0], Chat: anaChat, FromMe: true, TS: 9, Kind: "video", Status: 1}))
	if len(m.out) != 1 || !strings.Contains(tela(m), "faltam 2 de 3") {
		t.Fatalf("%s", tela(m))
	}
	// Editar traz só os que faltam.
	rodar(m, alt(m, 'j'))
	if m.attach == nil || len(m.attach.more) != 1 || !strings.HasSuffix(m.attach.path, "1.mp4") {
		t.Fatalf("%+v", m.attach)
	}
}

func TestEdicaoQueFalhaVoltaAoCampo(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	minha := ipc.Message{ID: "m", Chat: anaChat, FromMe: true, TS: time.Now().UnixMilli(), Kind: "text", Text: "antigo", Status: 1}
	prep := func() tea.Cmd {
		m.Update(msgsMsg{chat: anaChat, msgs: []ipc.Message{minha}})
		rodar(m, alt(m, 'e'))
		m.input.SetValue("novo")
		return enter(m)
	}
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	rodar(m, prep())
	if m.editing == nil || m.editing.ID != "m" || m.input.Value() != "novo" || len(m.out) != 0 {
		t.Fatalf("%+v %q %+v", m.editing, m.input.Value(), m.out)
	}
	m.editing = nil
	m.input.Reset()
	// Campo ocupado: fica recuperável.
	cmd := prep()
	digitar(m, "outra")
	rodar(m, cmd)
	if m.input.Value() != "outra" || m.editing != nil || len(m.out) != 1 || !strings.Contains(tela(m), "edição: novo") {
		t.Fatalf("%q\n%s", m.input.Value(), tela(m))
	}
	m.input.Reset()
	d.responde(nil)
	rodar(m, enter(m))
	if len(m.out) != 0 || len(d.pedidos(ipc.OpEdit)) != 3 {
		t.Fatalf("%+v", m.out)
	}
	// Texto vazio não apaga o modo de edição.
	m.Update(msgsMsg{chat: anaChat, msgs: []ipc.Message{minha}})
	rodar(m, alt(m, 'e'))
	m.input.SetValue("  ")
	rodar(m, enter(m))
	if m.editing == nil {
		t.Fatal("saiu da edição")
	}
}

func TestFormularioQueFalhaVoltaPreenchido(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	m.openPollForm()
	for i, v := range []string{"Onde?", "Praia", "Serra"} {
		m.form.fields[i].in.SetValue(v)
	}
	rodar(m, tecla(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}))
	if len(m.out) != 1 || m.form != nil {
		t.Fatalf("%+v", m.out)
	}
	rodar(m, alt(m, 'j'))
	if m.form == nil || m.form.fields[0].in.Value() != "Onde?" || m.form.fields[2].in.Value() != "Serra" || len(m.out) != 0 {
		t.Fatalf("%+v", m.form)
	}
	m.closeForm()
	m.openEventForm()
	for i, v := range []string{"Festa", "25/12/2030", "20:30", "casa", "traga gelo"} {
		m.form.fields[i].in.SetValue(v)
	}
	rodar(m, tecla(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}))
	rodar(m, alt(m, 'j'))
	if m.form == nil {
		t.Fatal("o evento não voltou")
	}
	for i, v := range []string{"Festa", "25/12/2030", "20:30", "casa", "traga gelo"} {
		if got := m.form.fields[i].in.Value(); got != v {
			t.Errorf("campo %d: %q", i, got)
		}
	}
	m.closeForm()
	// Resposta a status: a conversa pode nem existir na lista.
	f := ipc.Message{ID: "s1", Chat: statusChat, Sender: "caio@s.whatsapp.net", SenderName: "Caio", Text: "praia"}
	m.replyStatusForm(f)
	m.form.fields[0].in.SetValue("que lindo")
	rodar(m, tecla(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt}))
	if c, ok := m.chatByJID("caio@s.whatsapp.net"); !ok || c.Name != "Caio" {
		t.Fatal("sem conversa onde recuperar")
	}
	if p := d.pedidos(ipc.OpSend); len(p) != 1 || p[0].ReplyTo != statusChat+"|s1" {
		t.Fatalf("%+v", p)
	}
	vai(m, "caio@s.whatsapp.net")
	if len(m.msgs) != 1 || m.msgs[0].Status != statusFailed {
		t.Fatalf("%+v", m.msgs)
	}
}

func TestDesconectarApagaOOutbox(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	digitar(m, "oi")
	rodar(m, enter(m))
	if len(noDisco(t)) != 1 {
		t.Fatal("não gravou")
	}
	m.Update(statusMsg{State: "logged_out", Me: "5511@s.whatsapp.net"})
	if len(noDisco(t)) != 0 || len(m.out) != 0 || slices.ContainsFunc(m.msgs, isLocal) {
		t.Fatalf("%+v", m.out)
	}
	// A resposta atrasada não regrava nada.
	m.Update(outDoneMsg{id: "x", err: errors.New("tarde")})
	if len(noDisco(t)) != 0 {
		t.Fatal("voltou")
	}
}

// A resposta da notificação que falhou aparece na TUI aberta.
func TestOutboxDoDaemonAparece(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	id := ipc.NewMsgID()
	_ = outbox.Put("5511", outbox.Item{ID: id, State: outbox.Failed, Err: "sem rede", Kind: "text", Label: "chego já", Text: "chego já",
		Req: ipc.Request{Op: ipc.OpSend, Chat: anaChat, Text: "chego já", MsgID: id}})
	b, _ := json.Marshal(anaChat)
	rodar(m, m.onEvent(ipc.Frame{Event: ipc.EvOutbox, Data: b}))
	if s := tela(m); !strings.Contains(s, "chego já") || !strings.Contains(s, "não enviada: sem rede") {
		t.Fatalf("%s", s)
	}
}

func TestPendentesFicamNoFim(t *testing.T) {
	dados(t)
	d := novoDaemonFalso(t)
	m := tuiNova(t, d)
	d.responde(func(ipc.Request) error { return errors.New("não deu") })
	digitar(m, "oi")
	rodar(m, enter(m))
	local := m.msgs[0].ID
	m.setSel(0)
	rodar(m, evento(m, ipc.EvMessage, ipc.Message{ID: "nova", Chat: anaChat, TS: time.Now().UnixMilli() + 5000, Kind: "text", Text: "dela"}))
	if got := ids(m); !slices.Equal(got, []string{"nova", local}) {
		t.Fatalf("%v", got)
	}
	m.Update(msgsMsg{chat: anaChat, older: true, msgs: []ipc.Message{{ID: "velha", Chat: anaChat, TS: 1, Kind: "text", Text: "x"}}})
	if got := ids(m); !slices.Equal(got, []string{"velha", "nova", local}) {
		t.Fatalf("%v", got)
	}
}
