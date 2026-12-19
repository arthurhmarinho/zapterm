package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestAddReceipts(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const chat = "1@s.whatsapp.net"
	if err := s.AddReceipts(chat, []string{"m1", "m2", "m3"}, "u@s.whatsapp.net", 2, 1000); err != nil {
		t.Fatal(err)
	}
	// Primeiro horário prevalece.
	if err := s.AddReceipts(chat, []string{"m1", "m2"}, "u@s.whatsapp.net", 2, 2000); err != nil {
		t.Fatal(err)
	}
	if err := s.AddReceipts(chat, []string{"m2"}, "u@s.whatsapp.net", 3, 3000); err != nil {
		t.Fatal(err)
	}
	r1, err := s.Receipts(chat, "m1")
	if err != nil || len(r1) != 1 || r1[0].Delivered != 1000 || r1[0].Read != 0 {
		t.Fatalf("m1 inesperado: %+v err=%v", r1, err)
	}
	r2, err := s.Receipts(chat, "m2")
	if err != nil || len(r2) != 1 || r2[0].Delivered != 1000 || r2[0].Read != 3000 {
		t.Fatalf("m2 inesperado: %+v err=%v", r2, err)
	}
	r3, err := s.Receipts(chat, "m3")
	if err != nil || len(r3) != 1 || r3[0].Delivered != 1000 {
		t.Fatalf("m3 inesperado: %+v err=%v", r3, err)
	}
}

func TestWithTxCommitAndRollback(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "tx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const chat = "2@s.whatsapp.net"
	sentinel := errors.New("falha simulada")

	// Rollback desfaz tudo.
	err = s.WithTx(func(tx *Store) error {
		if err := tx.UpsertChat(chat, "Teste", false, 1000, 1); err != nil {
			return err
		}
		if _, err := tx.SaveMessage(ipc.Message{ID: "x1", Chat: chat, Sender: chat, TS: 1000, Kind: "text", Text: "oi"}, nil, false, false); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("erro inesperado: %v", err)
	}
	if _, _, err := s.Message(chat, "x1"); err == nil {
		t.Fatal("mensagem x1 não devia existir após rollback")
	}

	// Commit persiste tudo, inclusive chamadas aninhadas.
	err = s.WithTx(func(tx *Store) error {
		if err := tx.UpsertChat(chat, "Teste", false, 2000, 1); err != nil {
			return err
		}
		return tx.WithTx(func(inner *Store) error {
			if _, err := inner.SaveMessage(ipc.Message{ID: "x2", Chat: chat, Sender: chat, TS: 2000, Kind: "text", Text: "olá"}, nil, false, false); err != nil {
				return err
			}
			_, err := inner.SetStarred(chat, "x2", true)
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := s.Message(chat, "x2")
	if err != nil || !m.Starred || m.Text != "olá" {
		t.Fatalf("mensagem x2 inesperada: %+v err=%v", m, err)
	}
}
