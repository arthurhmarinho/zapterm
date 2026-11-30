package store

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestMigracaoLimpaAsApagadas(t *testing.T) {
	s := abrir(t, bancoAntigo(t, 20,
		`INSERT INTO messages (chat, id, sender, from_me, ts, kind, text, raw, quote_id, quote_text) VALUES
		 ('1@s.whatsapp.net', 'r', '1@s.whatsapp.net', 0, 10, 'revoked', '', x'01', 'q', 'citada'),
		 ('1@s.whatsapp.net', 'v', '1@s.whatsapp.net', 0, 11, 'text', 'oi', x'02', 'q', 'citada')`))
	if m, raw, err := s.Message("1@s.whatsapp.net", "r"); err != nil || len(raw) != 0 || m.HasRaw || m.Quote != nil {
		t.Fatalf("%+v %v %v", m, raw, err)
	}
	if m, raw, _ := s.Message("1@s.whatsapp.net", "v"); !bytes.Equal(raw, []byte{2}) || m.Quote == nil {
		t.Fatalf("mexeu na que vale: %+v", m)
	}
	if ok, err := s.EditMessage("1@s.whatsapp.net", "v", "text", "novo", []byte{3}, 5); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if err := s.AddPendingChange(PendingChange{Chat: "c", Target: "t", Event: "e"}); err != nil {
		t.Fatal(err)
	}
}

func TestEdicaoERemocaoNoBanco(t *testing.T) {
	s := novo(t)
	const c = "1@s.whatsapp.net"
	s.SaveMessage(ipc.Message{ID: "a", Chat: c, Sender: c, TS: 1, Kind: "text", Text: "um",
		Quote: &ipc.Quote{ID: "q", Text: "x"}}, []byte{1}, false, false)
	edita := func(text string, raw []byte, ts int64) bool {
		ok, err := s.EditMessage(c, "a", "text", text, raw, ts)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !edita("dois", []byte{2}, 20) || edita("velha", []byte{9}, 19) || !edita("três", nil, 20) {
		t.Fatal("ordem das edições")
	}
	if m, raw, _ := s.Message(c, "a"); m.Text != "três" || !bytes.Equal(raw, []byte{2}) || m.Quote == nil {
		t.Fatalf("%+v %v", m, raw)
	}
	if ch, _ := s.Chat(c); ch.LastText != "três" {
		t.Fatalf("prévia: %q", ch.LastText)
	}
	if ok, _ := s.RevokeMessage(c, "a"); !ok {
		t.Fatal("não apagou")
	}
	if ok, _ := s.RevokeMessage(c, "a"); ok {
		t.Fatal("apagou duas vezes")
	}
	if edita("voltou", []byte{3}, 99) {
		t.Fatal("editou apagada")
	}
	if ok, _ := s.UpdateMessage(c, "a", "text", "voltou", true); ok {
		t.Fatal("mudou apagada")
	}
	if ok, _ := s.SetRaw(c, "a", []byte{1}); ok {
		t.Fatal("protobuf em apagada")
	}
	// A mesma mensagem de novo (retransmissão, histórico) não devolve o conteúdo.
	s.SaveMessage(ipc.Message{ID: "a", Chat: c, Sender: c, TS: 1, Kind: "text", Text: "um"}, []byte{1}, false, false)
	if m, raw, _ := s.Message(c, "a"); m.Kind != "revoked" || len(raw) != 0 || m.Quote != nil {
		t.Fatalf("%+v %v", m, raw)
	}
	if ch, _ := s.Chat(c); ch.LastText != "" {
		t.Fatalf("prévia: %q", ch.LastText)
	}
}

func TestLimitesDasMudancasPendentes(t *testing.T) {
	s := novo(t)
	conta := func() (n int) { s.db.QueryRow(`SELECT count(*) FROM pending_changes`).Scan(&n); return }
	for i := range pendingPerTarget + 5 {
		s.AddPendingChange(PendingChange{Chat: "c", Target: "t", Event: fmt.Sprint("e", i), TS: int64(i)})
	}
	if n := conta(); n != pendingPerTarget {
		t.Fatalf("por mensagem: %d", n)
	}
	s.AddPendingChange(PendingChange{Chat: "c", Target: "t", Event: "e20", TS: 20}) // repetida
	if n := conta(); n != pendingPerTarget {
		t.Fatalf("repetida: %d", n)
	}
	s.AddPendingChange(PendingChange{Chat: "c", Target: "grande", Event: "e", Msg: make([]byte, pendingChangeSize+1)})
	for i := range pendingChangeMax + 10 {
		if err := s.AddPendingChange(PendingChange{Chat: "c", Target: fmt.Sprint(i), Event: "e"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := conta(); n != pendingChangeMax {
		t.Fatalf("total: %d", n)
	}
	// Vencida não se aplica e sai.
	velha := time.Now().Add(-pendingChangeTTL - time.Minute).UnixMilli()
	s.db.Exec(`UPDATE pending_changes SET added = ?`, velha)
	if l, _ := s.TakePendingChanges("c", "100"); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	s.AddPendingChange(PendingChange{Chat: "c", Target: "nova", Event: "b", TS: 2})
	s.AddPendingChange(PendingChange{Chat: "c", Target: "nova", Event: "a", TS: 1})
	if n := conta(); n != 2 {
		t.Fatalf("as vencidas ficaram: %d", n)
	}
	l, err := s.TakePendingChanges("c", "nova")
	if err != nil || len(l) != 2 || l[0].Event != "a" || conta() != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	s.AddPendingChange(PendingChange{Chat: "c", Target: "x", Event: "a"})
	s.DeleteChat("c")
	if conta() != 0 {
		t.Fatal("apagar a conversa deixou pendentes")
	}
}
