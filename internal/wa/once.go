package wa

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Envio idempotente: a TUI escolhe o ID da mensagem. O pedido repetido (a TUI
// não soube se saiu) devolve a mensagem que já foi, ou espera a que está indo.

type msgIDKey struct{}

// withMsgID faz o próximo envio deste contexto usar o ID.
func withMsgID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, msgIDKey{}, id)
}

// msgIDOf é o ID pedido para o envio ("" = o whatsmeow escolhe).
func msgIDOf(ctx context.Context) string {
	id, _ := ctx.Value(msgIDKey{}).(string)
	return id
}

// flight é um envio em andamento.
type flight struct {
	done chan struct{}
	data any
	err  error
}

type flights struct {
	mu sync.Mutex
	m  map[string]*flight // conversa|ID
}

var errBadMsgID = errors.New("ID de mensagem inválido")

// once roda o envio com o ID id, no máximo uma vez: se a mensagem já foi,
// devolve-a; se está indo, espera o mesmo resultado.
func (d *Daemon) once(ctx context.Context, chat, id string, run func(context.Context) (any, error)) (any, error) {
	if id == "" {
		return run(ctx)
	}
	if !ipc.ValidMsgID(id) {
		return nil, errBadMsgID
	}
	jid, err := types.ParseJID(chat)
	if err != nil {
		return nil, fmt.Errorf("chat inválido: %w", err)
	}
	key := jid.String() + "|" + id
	d.flying.mu.Lock()
	if f := d.flying.m[key]; f != nil {
		d.flying.mu.Unlock()
		select {
		case <-f.done:
			return f.data, f.err
		case <-ctx.Done():
			return nil, unconfirmed(ctx.Err())
		}
	}
	// Debaixo da trava: entre olhar o banco e marcar a decolagem não cabe outro.
	if m, ok, err := d.sentAlready(ctx, jid.String(), id); ok || err != nil {
		d.flying.mu.Unlock()
		return m, err
	}
	f := &flight{done: make(chan struct{}), err: errors.New("o envio foi interrompido")}
	if d.flying.m == nil {
		d.flying.m = map[string]*flight{}
	}
	d.flying.m[key] = f
	d.flying.mu.Unlock()
	defer func() { // mesmo se run entrar em pânico
		d.flying.mu.Lock()
		delete(d.flying.m, key)
		d.flying.mu.Unlock()
		close(f.done)
	}()
	data, err := run(withMsgID(ctx, id))
	f.data, f.err = data, err
	return data, err
}

// sentAlready procura a sua mensagem com esse ID na conversa.
func (d *Daemon) sentAlready(ctx context.Context, chat, id string) (any, bool, error) {
	m, _, err := d.st.Message(chat, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	case !m.FromMe:
		return nil, false, errBadMsgID // o ID é de outra pessoa
	}
	one := []ipc.Message{m}
	d.fillSenders(ctx, one)
	d.fillMentions(ctx, one)
	d.fillThumbs(one)
	d.fillCards(one)
	d.fillReactions(one)
	return one[0], true, nil
}

// sentCheck diz quais dos IDs já são mensagens suas na conversa.
func (d *Daemon) sentCheck(chat string, ids []string) ([]string, error) {
	out := []string{}
	for _, id := range ids {
		m, _, err := d.st.Message(chat, id)
		if err == nil && m.FromMe {
			out = append(out, id)
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return out, nil
}

// unconfirmed marca os erros depois dos quais a mensagem pode ter saído.
func unconfirmed(err error) error {
	if err == nil {
		return nil
	}
	var disc *whatsmeow.DisconnectedError
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, whatsmeow.ErrMessageTimedOut) || errors.Is(err, whatsmeow.ErrIQTimedOut) || errors.As(err, &disc) {
		return &unconfirmedError{err}
	}
	return err
}

type unconfirmedError struct{ err error }

func (e *unconfirmedError) Error() string { return ipc.UnconfirmedPrefix + e.err.Error() }
func (e *unconfirmedError) Unwrap() error { return e.err }
