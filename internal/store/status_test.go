package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// bancoAntigo cria um banco como o de uma versão anterior, parado depois de
// n migrações, e roda sql nele.
func bancoAntigo(t *testing.T, n int, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "velho.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	all := append([]string{schema}, migrations[:n]...)
	all = append(all, fmt.Sprintf(`PRAGMA user_version = %d`, n))
	for _, q := range append(all, stmts...) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return path
}

func abrir(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func novo(t *testing.T) *Store { return abrir(t, filepath.Join(t.TempDir(), "t.db")) }

// v0.1.1 (18 migrações) criava a conversa fantasma dos status.
func TestMigracaoTiraALinhaFantasmaDosStatus(t *testing.T) {
	s := abrir(t, bancoAntigo(t, 18,
		`INSERT INTO chats (jid, last_ts, unread) VALUES ('status@broadcast', 10, 2), ('1@s.whatsapp.net', 5, 1)`,
		`INSERT INTO messages (chat, id, sender, from_me, ts, kind, text)
		 VALUES ('status@broadcast', 's1', '1@s.whatsapp.net', 0, 10, 'text', 'praia')`))
	if _, err := s.Chat(StatusChat); err != sql.ErrNoRows {
		t.Fatalf("a linha fantasma continua: %v", err)
	}
	if msgs, _ := s.Messages(StatusChat, 10, 0); len(msgs) != 1 || msgs[0].Text != "praia" {
		t.Fatalf("os status sumiram: %+v", msgs)
	}
	if chats, _ := s.Chats(); len(chats) != 1 || chats[0].Unread != 1 {
		t.Fatalf("conversas: %+v", chats)
	}
}

func TestStatusNaoViraConversa(t *testing.T) {
	s := novo(t)
	if ok, err := s.SaveMessage(ipc.Message{ID: "s1", Chat: StatusChat, Sender: "1@s.whatsapp.net", TS: 10, Kind: "text",
		Text: "oi"}, nil, false, true); !ok || err != nil {
		t.Fatalf("gravando: %v %v", ok, err)
	}
	if err := s.UpsertChat(StatusChat, "Status", false, 20, 3); err != nil {
		t.Fatal(err)
	}
	_ = s.SetLocked(StatusChat, false)
	_, _ = s.SetEphemeral(StatusChat, 60)
	if _, err := s.Chat(StatusChat); err != sql.ErrNoRows {
		t.Fatalf("criou a linha: %v", err)
	}
}

func TestRegraDoQueEListavel(t *testing.T) {
	s := novo(t)
	s.SaveMessage(ipc.Message{ID: "1", Chat: "ok@s.whatsapp.net", TS: 1, Kind: "text", Text: "a"}, nil, false, false)
	s.SaveMessage(ipc.Message{ID: "1", Chat: "trancada@s.whatsapp.net", TS: 1, Kind: "text", Text: "a"}, nil, false, false)
	_ = s.SetLocked("trancada@s.whatsapp.net", true)
	_ = s.UpsertChat("vazia@s.whatsapp.net", "Vazia", false, 0, 0)
	// Banco de antes da migração com a linha dos status: a regra cobre.
	if _, err := s.db.Exec(`INSERT INTO chats (jid, last_ts) VALUES ('status@broadcast', 9)`); err != nil {
		t.Fatal(err)
	}
	chats, _ := s.Chats()
	if len(chats) != 1 || chats[0].JID != "ok@s.whatsapp.net" {
		t.Fatalf("lista: %+v", chats)
	}
	for jid, want := range map[string]bool{"ok@s.whatsapp.net": true, "trancada@s.whatsapp.net": false,
		"vazia@s.whatsapp.net": false, StatusChat: false, "desconhecida@s.whatsapp.net": false} {
		if got := s.Listable(jid); got != want {
			t.Errorf("Listable(%s) = %v", jid, got)
		}
	}
}

func TestStatusVistoGrava(t *testing.T) {
	s := novo(t)
	s.SaveMessage(ipc.Message{ID: "dela", Chat: StatusChat, Sender: "1@s.whatsapp.net", TS: 1, Kind: "text", Text: "a"}, nil, false, false)
	s.SaveMessage(ipc.Message{ID: "meu", Chat: StatusChat, FromMe: true, TS: 2, Kind: "text", Text: "b"}, nil, false, false)
	s.SaveMessage(ipc.Message{ID: "dela", Chat: "1@s.whatsapp.net", TS: 1, Kind: "text", Text: "c"}, nil, false, false)
	if n, err := s.MarkStatusSeen([]string{"dela", "meu", "nao-existe"}); n != 1 || err != nil {
		t.Fatalf("marcou %d: %v", n, err)
	}
	if n, _ := s.MarkStatusSeen([]string{"dela"}); n != 0 {
		t.Fatal("marcou de novo o que já estava visto")
	}
	for _, c := range []struct {
		chat, id string
		want     int
	}{{StatusChat, "dela", 3}, {StatusChat, "meu", 0}, {"1@s.whatsapp.net", "dela", 0}} {
		if m, _, _ := s.Message(c.chat, c.id); m.Status != c.want {
			t.Errorf("%s/%s: %d, quer %d", c.chat, c.id, m.Status, c.want)
		}
	}
}
