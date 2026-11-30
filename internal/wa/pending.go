package wa

import (
	"context"
	"errors"
	"strings"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Mensagem que chegou e não deu para decifrar: o WhatsApp pede de novo a quem
// mandou. Até lá a conversa mostra "aguardando esta mensagem"; a retransmissão
// traz o mesmo ID e toma o lugar da linha, sem contar nem notificar de novo.

const waitingText = "Aguardando esta mensagem. Abra o WhatsApp no celular se ela demorar."

func (d *Daemon) onUndecryptable(ctx context.Context, e *events.UndecryptableMessage) {
	i := e.Info
	switch {
	case e.DecryptFailMode == events.DecryptFailHide: // reação, voto, edição: não é uma mensagem
		return
	case i.Category == "peer" || i.Type == "reaction" || i.Type == "poll":
		return
	case i.Chat.Server == types.BroadcastServer || i.Chat.Server == types.NewsletterServer:
		return // status e canais: sem linha na conversa
	case i.ID == "" || i.Chat.IsEmpty():
		return
	}
	chat := d.normalize(ctx, i.Chat)
	sender := d.normalize(ctx, i.Sender)
	m := ipc.Message{ID: i.ID, Chat: chat.String(), Sender: sender.String(), SenderName: d.contactName(ctx, sender, i.PushName),
		FromMe: i.IsFromMe, TS: i.Timestamp.UnixMilli(), Kind: ipc.KindWaiting, Text: waitingText}
	if e.UnavailableType == events.UnavailableTypeViewOnce {
		// Não virá: aparelho conectado não recebe visualização única.
		m.Kind, m.Text = "other", "[visualização única]"
	}
	if m.FromMe {
		m.SenderName = "você"
	}
	isNew, err := d.st.SaveMessage(m, nil, chat.Server == types.GroupServer, !m.FromMe)
	if err != nil || !isNew {
		return // já avisado, ou a mensagem já está aqui
	}
	d.srv.Broadcast(ipc.EvMessage, m)
	d.ensureName(chat)
	c := d.pushChat(m.Chat)
	if !m.FromMe {
		go d.notify(m, chat, c.Name)
	}
}

// fillPending põe a retransmissão no lugar da linha "aguardando". true se a
// mensagem era esperada (e já foi tratada).
func (d *Daemon) fillPending(ctx context.Context, m ipc.Message, raw []byte) bool {
	ok, err := d.st.ReplacePending(m, raw)
	if err != nil {
		d.log.Error("retransmissão", "err", err)
	}
	if !ok {
		return false
	}
	d.pushUpdate(m.Chat, m.ID)
	d.pushChat(m.Chat)
	return true
}

// dropPending: a retransmissão não era conteúdo (reação, protocolo): a linha
// "aguardando" sai.
func (d *Daemon) dropPending(chat, id string) {
	ok, err := d.st.DropPending(chat, id)
	if err != nil || !ok {
		return
	}
	d.srv.Broadcast(ipc.EvUpdate, ipc.Message{ID: id, Chat: chat, Kind: "deleted"})
	d.pushChat(chat)
}

// unwrapEvent deixa no evento o conteúdo sem os envelopes.
func unwrapEvent(e *events.Message) {
	if in := unwrapContent(e.Message); in != nil && !proto.Equal(in, e.Message) {
		c := *e
		c.Message = in
		*e = c
	}
}

// ownLine: linha que o zapterm criou (sistema ou chamada), sem mensagem no
// WhatsApp por trás; não leva recibo nem serve de referência.
func ownLine(m ipc.Message) bool {
	return m.Kind == ipc.KindSystem || strings.HasPrefix(m.ID, "call-")
}

var errOwnLine = errors.New("essa linha não é uma mensagem")

// lineOpAllowed recusa agir sobre linhas de sistema (e, para encaminhar, sobre
// o que ainda não chegou).
func (d *Daemon) lineOpAllowed(req ipc.Request) error {
	chat := req.Chat
	switch req.Op {
	case ipc.OpForward:
		chat = req.SrcChat
	case ipc.OpReact, ipc.OpRevoke, ipc.OpEdit, ipc.OpPin, ipc.OpKeep, ipc.OpStar, ipc.OpDeleteMe, ipc.OpPollVote, ipc.OpEventRSVP:
	default:
		return nil
	}
	m, _, err := d.st.Message(chat, req.Msg)
	if err != nil {
		return nil // quem trata a operação dá o erro
	}
	if m.Kind == ipc.KindSystem || m.Kind == ipc.KindWaiting && req.Op != ipc.OpDeleteMe {
		return errOwnLine
	}
	return nil
}
