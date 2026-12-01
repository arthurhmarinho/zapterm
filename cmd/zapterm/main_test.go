package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Com a variável, o binário de teste é o zapterm: cada comando roda num
// processo filho, com pastas e socket próprios.
func TestMain(m *testing.M) {
	if os.Getenv("ZAPTERM_TEST_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

type caixa struct {
	t    *testing.T
	dir  string
	sock string
}

func novaCaixa(t *testing.T) *caixa {
	t.Helper()
	dir := t.TempDir()
	return &caixa{t, dir, filepath.Join(dir, "z.sock")}
}

// roda executa o comando isolado: sem HOME, D-Bus, tela nem socket de quem roda.
func (c *caixa) roda(args ...string) (stdout, stderr string, code int) {
	c.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		c.t.Fatal(err)
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = []string{"ZAPTERM_TEST_MAIN=1", "HOME=" + c.dir, "PATH=" + c.dir, "ZAPTERM_SOCKET=" + c.sock, "NO_COLOR=1", "TZ=UTC",
		"XDG_DATA_HOME=" + c.dir + "/data", "XDG_CACHE_HOME=" + c.dir + "/cache", "XDG_CONFIG_HOME=" + c.dir + "/config",
		"XDG_RUNTIME_DIR=" + c.dir}
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	t := time.AfterFunc(15*time.Second, func() { cmd.Process.Kill() })
	defer t.Stop()
	_ = cmd.Wait()
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

// daemon sobe um daemon de mentira no socket da caixa.
func (c *caixa) daemon() func() []ipc.Request {
	c.t.Helper()
	var mu sync.Mutex
	var reqs []ipc.Request
	var srv *ipc.Server
	srv, err := ipc.Listen(c.sock, func(_ uint64, r ipc.Request) (any, error) {
		mu.Lock()
		reqs = append(reqs, r)
		mu.Unlock()
		switch r.Op {
		case ipc.OpChats:
			return []ipc.Chat{{JID: "1@s.whatsapp.net", Name: "Ana", LastTS: 1000, LastText: "oi\ntudo?", Unread: 2}}, nil
		case ipc.OpMessages:
			return []ipc.Message{{ID: "1", SenderName: "Ana", Text: "oi", TS: 1000}}, nil
		case ipc.OpSend:
			return ipc.Message{ID: "novo"}, nil
		case ipc.OpMedia:
			return ipc.Media{Path: "/x/foto.jpg", Mime: "image/jpeg"}, nil
		case ipc.OpUnread:
			return ipc.Unread{Chats: 1, Messages: 2, Top: []ipc.UnreadChat{{Name: "Ana", Unread: 2}}}, nil
		case ipc.OpShutdown:
			time.AfterFunc(50*time.Millisecond, func() { srv.Close() })
		}
		return nil, nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		c.t.Fatal(err)
	}
	go srv.Serve()
	c.t.Cleanup(func() { srv.Close() })
	return func() []ipc.Request { mu.Lock(); defer mu.Unlock(); return append([]ipc.Request(nil), reqs...) }
}

func TestSubcomandosSemDaemon(t *testing.T) {
	c := novaCaixa(t)
	for _, caso := range []struct {
		args     []string
		code     int
		out, err string
	}{
		{[]string{"version"}, 0, "zapterm ", ""},
		{[]string{"--version"}, 0, "zapterm ", ""},
		{[]string{"-v"}, 0, "zapterm ", ""},
		{[]string{"help"}, 0, "uso: zapterm [comando]", ""},
		{[]string{"-h"}, 0, "doctor", ""},
		{[]string{"nao-existe"}, 1, "", "comando desconhecido: nao-existe"},
		{[]string{"--opcao"}, 1, "", "comando desconhecido"},
		{[]string{"msgs"}, 1, "", "uso: zapterm msgs"},
		{[]string{"send", "1@s.whatsapp.net"}, 1, "", "uso: zapterm send"},
		{[]string{"media", "1@s.whatsapp.net"}, 1, "", "uso: zapterm media"},
		{[]string{"chats"}, 1, "", "daemon não está rodando"},
		{[]string{"send", "x", "oi"}, 1, "", "daemon não está rodando"},
		{[]string{"tail"}, 1, "", "daemon não está rodando"},
		{[]string{"stop"}, 0, "não está rodando", ""},
		{[]string{"config"}, 0, "config.toml", ""},
		{[]string{"doctor"}, 0, "", ""},
	} {
		out, errs, code := c.roda(caso.args...)
		if code != caso.code || !strings.Contains(out, caso.out) || !strings.Contains(errs, caso.err) {
			t.Errorf("%v: %d\n%s\n%s", caso.args, code, out, errs)
		}
	}
	if st, err := os.Stat(filepath.Join(c.dir, "config", "zapterm", "config.toml")); err != nil || st.Size() == 0 {
		t.Errorf("config: %v", err)
	}
}

func TestSubcomandosComDaemon(t *testing.T) {
	c := novaCaixa(t)
	reqs := c.daemon()
	if out, _, code := c.roda("chats"); code != 0 || !strings.Contains(out, "Ana") || !strings.Contains(out, "(2)") || !strings.Contains(out, "oi tudo?") {
		t.Fatalf("%d %s", code, out)
	}
	if out, _, code := c.roda("msgs", "1@s.whatsapp.net", "5"); code != 0 || !strings.Contains(out, "Ana: oi") {
		t.Fatalf("%d %s", code, out)
	}
	if out, _, code := c.roda("send", "1@s.whatsapp.net", "bom", "dia"); code != 0 || !strings.Contains(out, "enviada: novo") {
		t.Fatalf("%d %s", code, out)
	}
	if out, _, code := c.roda("media", "1@s.whatsapp.net", "9"); code != 0 || !strings.Contains(out, "/x/foto.jpg") {
		t.Fatalf("%d %s", code, out)
	}
	out, _, code := c.roda("unread", "--json")
	var u map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &u) != nil {
		t.Fatalf("%d %s", code, out)
	}
	if out, _, code := c.roda("stop"); code != 0 || !strings.Contains(out, "daemon encerrado") {
		t.Fatalf("%d %s", code, out)
	}
	var vistos []string
	for _, r := range reqs() {
		switch r.Op {
		case ipc.OpMessages:
			if r.Chat != "1@s.whatsapp.net" || r.Limit != 5 {
				t.Errorf("%+v", r)
			}
		case ipc.OpSend:
			if r.Text != "bom dia" {
				t.Errorf("%+v", r)
			}
		}
		vistos = append(vistos, r.Op)
	}
	if vistos[len(vistos)-1] != ipc.OpShutdown {
		t.Fatalf("%v", vistos)
	}
}
