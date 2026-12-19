package tui

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

type fakeCWDaemon struct {
	mu  sync.Mutex
	ops []ipc.Request
	srv *ipc.Server
	cli *ipc.Client
}

func newFakeCWDaemon(t *testing.T, initial []ipc.Call, chats []ipc.Chat) *fakeCWDaemon {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "cw.sock")
	fd := &fakeCWDaemon{}
	srv, err := ipc.Listen(sock, func(_ uint64, req ipc.Request) (any, error) {
		fd.mu.Lock()
		fd.ops = append(fd.ops, req)
		fd.mu.Unlock()
		switch req.Op {
		case ipc.OpCalls:
			return initial, nil
		case ipc.OpChats:
			return chats, nil
		default:
			return nil, nil
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	cli, err := ipc.Dial(sock)
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	fd.srv, fd.cli = srv, cli
	t.Cleanup(func() {
		cli.Close()
		srv.Close()
	})
	return fd
}

func (fd *fakeCWDaemon) lastOp() (ipc.Request, bool) {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if len(fd.ops) == 0 {
		return ipc.Request{}, false
	}
	return fd.ops[len(fd.ops)-1], true
}

func (fd *fakeCWDaemon) hasOp(op string) bool {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	for _, r := range fd.ops {
		if r.Op == op {
			return true
		}
	}
	return false
}

func TestCallWinModesAndKittyFrame(t *testing.T) {
	now := time.Now()
	call := ipc.Call{
		ID:           "c1",
		Chat:         "5511999999999@s.whatsapp.net",
		Msg:          "call-c1",
		Name:         "Maria",
		Video:        true,
		State:        ipc.CallAnswered,
		Since:        now.Add(-65 * time.Second).UnixMilli(),
		Here:         true,
		Muted:        true,
		CameraOn:     true,
		Participants: []string{"Maria", "João"},
		Note:         "rede instável",
	}

	m := newCallWinModel(nil)
	m.w, m.h = 60, 24
	m.now = now
	m.call = call
	m.has = true
	m.loaded = true
	m.kitty = true

	// Modo voz/cartão (sem frame ainda)
	out := ansi.Strip(m.View().Content)
	for _, want := range []string{"Maria", "01:05", "MUDO", "CÂMERA LIGADA", "rede instável", "João"} {
		if !strings.Contains(out, want) {
			t.Fatalf("cartão não contém %q:\n%s", want, out)
		}
	}

	// Modo vídeo (com EvCallFrame)
	raw, _ := json.Marshal(ipc.CallFrame{ID: "c1", Path: "/tmp/frame-0.png", Width: 480, Height: 270, Seq: 1})
	m.Update(callWinEventMsg{Event: ipc.EvCallFrame, Data: raw})
	vout := m.View().Content
	if !strings.Contains(vout, "\x1b_Ga=T,U=1,f=100,t=f,i=1,") {
		t.Fatalf("saída de vídeo não usou ID fixo i=1 do Kitty: %q", vout)
	}

	// Modo seletor "+ Pessoa"
	m.Update(callWinChatsMsg{chats: []ipc.Chat{
		{JID: "5511999999999@s.whatsapp.net", Name: "Maria", Kind: "dm"},
		{JID: "5511777777777@s.whatsapp.net", Name: "Carlos", Kind: "dm"},
		{JID: "123@g.us", Name: "Grupo", Kind: "group"},
	}})
	m.picking = true
	pout := ansi.Strip(m.View().Content)
	if !strings.Contains(pout, "Carlos") || strings.Contains(pout, "Maria") || strings.Contains(pout, "Grupo") {
		t.Fatalf("filtro do seletor inesperado:\n%s", pout)
	}
}

func TestCallWinButtonClicksAndQuit(t *testing.T) {
	initial := []ipc.Call{{
		ID:    "c1",
		Chat:  "5511999999999@s.whatsapp.net",
		Msg:   "call-c1",
		Name:  "Maria",
		State: ipc.CallAnswered,
		Since: time.Now().UnixMilli(),
		Here:  true,
	}}
	chats := []ipc.Chat{{JID: "5511777777777@s.whatsapp.net", Name: "Carlos", Kind: "dm"}}
	fd := newFakeCWDaemon(t, initial, chats)

	m := newCallWinModel(fd.cli)
	m.w, m.h = 64, 24
	m.call = initial[0]
	m.has = true
	m.loaded = true
	_ = m.View()

	runCmd := func(cmd tea.Cmd) tea.Msg {
		if cmd == nil {
			return nil
		}
		return cmd()
	}

	clickBtn := func(id string) tea.Msg {
		for _, b := range m.buttons {
			if b.id == id {
				_, cmd := m.onClick(tea.MouseClickMsg{X: b.x0 + 1, Y: m.h - 2, Button: tea.MouseLeft})
				return runCmd(cmd)
			}
		}
		t.Fatalf("botão %q não encontrado: %+v", id, m.buttons)
		return nil
	}

	clickBtn("mute")
	if op, ok := fd.lastOp(); !ok || op.Op != ipc.OpMuteCall || op.Text != "1" {
		t.Fatalf("esperava OpMuteCall=1, obteve %+v", op)
	}

	clickBtn("camera")
	if op, ok := fd.lastOp(); !ok || op.Op != ipc.OpCallVideo || op.Text != "1" {
		t.Fatalf("esperava OpCallVideo=1, obteve %+v", op)
	}

	msg := clickBtn("add")
	if msg != nil {
		m.Update(msg)
	}
	if !m.picking {
		t.Fatal("botão + Pessoa não abriu o seletor")
	}
	_, cmd := m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCmd(cmd)
	if op, ok := fd.lastOp(); !ok || op.Op != ipc.OpCallAddParticipant || op.Chat != "5511777777777@s.whatsapp.net" {
		t.Fatalf("esperava OpCallAddParticipant, obteve %+v", op)
	}

	clickBtn("hangup")
	if op, ok := fd.lastOp(); !ok || op.Op != ipc.OpHangupCall {
		t.Fatalf("esperava OpHangupCall, obteve %+v", op)
	}

	// q / esc fecha sem desligar (novo modelo sem hangup registrado)
	fd2 := newFakeCWDaemon(t, initial, nil)
	m2 := newCallWinModel(fd2.cli)
	m2.call = initial[0]
	m2.has = true
	_, qcmd := m2.onKey(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if qcmd == nil {
		t.Fatal("q não encerrou a janela")
	}
	if fd2.hasOp(ipc.OpHangupCall) {
		t.Fatal("q não deveria enviar OpHangupCall")
	}

	// EvCall(CallEnded) encerra a janela
	ended, _ := json.Marshal(ipc.Call{ID: "c1", Msg: "call-c1", State: ipc.CallEnded})
	_, ecmd := m2.Update(callWinEventMsg{Event: ipc.EvCall, Data: ended})
	if ecmd == nil {
		t.Fatal("EvCall(CallEnded) não encerrou a janela")
	}
}

func TestHeaderVoiceAndVideoButtonsConfirmation(t *testing.T) {
	origLaunch := launchCallWindow
	launched := make(chan struct{}, 2)
	launchCallWindow = func() error {
		launched <- struct{}{}
		return nil
	}
	t.Cleanup(func() { launchCallWindow = origLaunch })

	m, d := tuiComChamadas(t, semChamadas)
	m.canCall = true
	m.active = "5511999999999@s.whatsapp.net"
	m.activeChat = ipc.Chat{JID: m.active, Name: "Maria", Kind: "dm"}
	buttons := ansi.Strip(m.callButtons())
	if !strings.Contains(buttons, "ligar") || !strings.Contains(buttons, "vídeo") {
		t.Fatalf("cabeçalho sem botões ligar e vídeo: %q", buttons)
	}

	// Vídeo: 1º toque arma confirmação, 2º inicia com Text="video"
	if cmd := m.askVideoCall(); cmd != nil {
		t.Fatal("1º askVideoCall não deveria ligar direto")
	}
	if !m.callIsArmedVideo() || m.callIsArmed() {
		t.Fatal("estado de confirmação vídeo/voz deveria ser separado")
	}
	cmd := m.askVideoCall()
	if cmd == nil {
		t.Fatal("2º askVideoCall não disparou ligação")
	}
	cmd()
	ops := d.ops()
	if len(ops) == 0 || !strings.Contains(ops[len(ops)-1], ipc.OpStartCall) {
		t.Fatalf("esperava OpStartCall video, obteve %+v", ops)
	}
	select {
	case <-launched:
	case <-time.After(time.Second):
		t.Fatal("launchCallWindow não foi chamada")
	}
}
