package store

import (
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestSoAPendenteETrocada(t *testing.T) {
	s := novo(t)
	const c = "1@s.whatsapp.net"
	espera := ipc.Message{ID: "p", Chat: c, Sender: c, SenderName: "Ana", TS: 10, Kind: ipc.KindWaiting, Text: "aguardando"}
	if ok, _ := s.SaveMessage(espera, nil, false, true); !ok {
		t.Fatal("não gravou")
	}
	if ok, _ := s.SaveMessage(espera, nil, false, true); ok {
		t.Fatal("o aviso repetido contou de novo")
	}
	chegou := ipc.Message{ID: "p", Chat: c, Sender: c, SenderName: "Ana", TS: 10, Kind: "text", Text: "oi",
		Quote: &ipc.Quote{ID: "q", Text: "x"}, Expires: 1 << 60}
	if ok, err := s.ReplacePending(chegou, []byte{1}); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	m, raw, _ := s.Message(c, "p")
	if m.Kind != "text" || m.Text != "oi" || m.Quote == nil || len(raw) != 1 || m.Expires == 0 {
		t.Fatalf("%+v", m)
	}
	if ch, _ := s.Chat(c); ch.Unread != 1 || ch.LastText != "oi" {
		t.Fatalf("contador e prévia: %+v", ch)
	}
	// Daqui em diante é uma mensagem comum: nada a troca.
	outra := chegou
	outra.Text = "trocada"
	if ok, _ := s.ReplacePending(outra, nil); ok {
		t.Fatal("trocou uma mensagem comum")
	}
	if ok, _ := s.SaveMessage(outra, nil, false, true); ok {
		t.Fatal("gravou por cima")
	}
	if ok, _ := s.DropPending(c, "p"); ok {
		t.Fatal("apagou uma mensagem comum")
	}
	if m, _, _ := s.Message(c, "p"); m.Text != "oi" {
		t.Fatalf("%+v", m)
	}
	if ch, _ := s.Chat(c); ch.Unread != 1 {
		t.Fatalf("não lidas: %d", ch.Unread)
	}
	// Uma "aguardando" não apaga o que já chegou.
	if ok, _ := s.ReplacePending(espera, nil); ok {
		t.Fatal("voltou a aguardar")
	}
}

func TestPendenteQueNaoEraMensagemSai(t *testing.T) {
	s := novo(t)
	const c = "1@s.whatsapp.net"
	s.SaveMessage(ipc.Message{ID: "a", Chat: c, Sender: c, TS: 5, Kind: "text", Text: "antes"}, nil, false, true)
	s.SaveMessage(ipc.Message{ID: "p", Chat: c, Sender: c, TS: 10, Kind: ipc.KindWaiting, Text: "aguardando"}, nil, false, true)
	if ok, err := s.DropPending(c, "p"); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if ch, _ := s.Chat(c); ch.Unread != 1 || ch.LastText != "antes" {
		t.Fatalf("%+v", ch)
	}
}

// Linha de sistema: não sobe a conversa, não conta, não aparece na busca.
func TestLinhaDeSistemaEDiscreta(t *testing.T) {
	s := novo(t)
	const g = "1@g.us"
	s.SaveMessage(ipc.Message{ID: "a", Chat: g, Sender: "x", SenderName: "Ana", TS: 5, Kind: "text", Text: "oi"}, nil, true, true)
	linha := ipc.Message{ID: "sys-1", Chat: g, TS: 10, Kind: ipc.KindSystem, Text: "Ana saiu"}
	if ok, _ := s.SaveMessage(linha, nil, true, true); !ok {
		t.Fatal("não gravou")
	}
	if ok, _ := s.SaveMessage(linha, nil, true, true); ok {
		t.Fatal("duplicou")
	}
	if ch, _ := s.Chat(g); ch.Unread != 1 || ch.LastTS != 5 || ch.LastText != "Ana: oi" {
		t.Fatalf("mexeu na conversa: %+v", ch)
	}
	if msgs, _ := s.Messages(g, 10, 0); len(msgs) != 2 || msgs[1].Kind != ipc.KindSystem {
		t.Fatalf("%+v", msgs)
	}
	if ok, _ := s.MarkReadUpTo(g, []string{"a"}); !ok {
		t.Fatal("recibo")
	}
	if ch, _ := s.Chat(g); ch.Unread != 0 {
		t.Fatalf("a linha contou como não lida: %d", ch.Unread)
	}
	if hits, _ := s.SearchMessages(SearchFilter{}, func(string) bool { return true }, 10); len(hits) != 1 {
		t.Fatalf("apareceu na busca: %+v", hits)
	}
	if n, _ := s.NewerThan(g, 5); n.ID != "" {
		t.Fatalf("serviu de âncora: %+v", n)
	}
}
