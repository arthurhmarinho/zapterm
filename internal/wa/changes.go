package wa

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/store"
)

// onChange trata as mensagens que mudam outra mensagem em vez de aparecer
// sozinhas: remoção ("apagar para todos"), edição e reação. Devolve true se
// a mensagem era uma delas (e não deve ser gravada como nova).
func (d *Daemon) onChange(ctx context.Context, e *events.Message, live bool) bool {
	chat := d.normalize(ctx, e.Info.Chat).String()

	if e.Message.GetProtocolMessage() != nil || e.Message.GetSecretEncryptedMessage() != nil {
		d.receivedChange(ctx, e, live)
		return true // mensagem de protocolo (ou edição cifrada) nunca aparece sozinha
	}

	r := e.Message.GetReactionMessage()
	if enc := e.Message.GetEncReactionMessage(); enc != nil {
		// Avisos de comunidade: a reação vem cifrada com o segredo da mensagem.
		if r = d.openReaction(ctx, e); r == nil {
			return true
		}
	}
	if r != nil {
		sender := d.normalize(ctx, e.Info.Sender).String()
		if e.Info.IsFromMe {
			sender = d.me()
		}
		ts := r.GetSenderTimestampMS()
		if ts == 0 {
			ts = e.Info.Timestamp.UnixMilli()
		}
		target := r.GetKey().GetID()
		if err := d.st.SetReaction(chat, target, sender, r.GetText(), ts); err != nil {
			d.log.Error("gravando reação", "err", err)
		} else if live {
			d.pushUpdate(chat, target)
			if !e.Info.IsFromMe && r.GetText() != "" {
				d.goSafe("aviso de reação", func() { d.notifyReaction(chat, target, sender, e.Info.PushName, r.GetText()) })
			}
		}
		return true
	}
	return false
}

// openReaction decifra a reação de um grupo de avisos; nil se não deu (sem o
// segredo da mensagem, por exemplo).
func (d *Daemon) openReaction(ctx context.Context, e *events.Message) *waE2E.ReactionMessage {
	dec := d.decReactFn
	if dec == nil {
		dec = d.cli.DecryptReaction
	}
	r, err := dec(ctx, e)
	if err != nil {
		d.log.Debug("reação cifrada", "err", err)
		return nil
	}
	if r.GetKey() == nil {
		r.Key = e.Message.GetEncReactionMessage().GetTargetMessageKey()
	}
	return r
}

// applyUpdate muda uma linha do próprio zapterm (a da chamada).
func (d *Daemon) applyUpdate(chat, id, kind, text string, edited, live bool) {
	ok, err := d.st.UpdateMessage(chat, id, kind, text, edited)
	if err != nil {
		d.log.Error("atualizando mensagem", "err", err)
		return
	}
	if ok && live {
		d.pushChanged(chat, id)
	}
}

// historyReactions grava as reações que vêm junto de cada mensagem no
// history sync.
func (d *Daemon) historyReactions(ctx context.Context, st *store.Store, cache *historyCache, chat types.JID, wm *waWeb.WebMessageInfo) {
	msgID := wm.GetKey().GetID()
	for _, r := range wm.GetReactions() {
		sender := chat.String()
		switch {
		case r.GetKey().GetFromMe():
			sender = d.me()
		case r.GetKey().GetParticipant() != "":
			if j, err := types.ParseJID(r.GetKey().GetParticipant()); err == nil {
				sender = d.normCached(ctx, cache, j).String()
			}
		}
		_ = st.SetReaction(chat.String(), msgID, sender, r.GetText(), r.GetSenderTimestampMS())
	}
}

// pushUpdate manda às TUIs a versão atual de uma mensagem.
func (d *Daemon) pushUpdate(chat, id string) {
	m, _, err := d.st.Message(chat, id)
	if err != nil {
		return
	}
	one := []ipc.Message{m}
	ctx := context.Background()
	d.fillSenders(ctx, one)
	d.fillMentions(ctx, one)
	d.fillThumbs(one)
	d.fillCards(one)
	d.fillReactions(one)
	d.fillTranscripts(one)
	d.srv.Broadcast(ipc.EvUpdate, one[0])
}

func (d *Daemon) fillReactions(msgs []ipc.Message) {
	if len(msgs) == 0 {
		return
	}
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	rs, err := d.st.Reactions(msgs[0].Chat, ids, d.me())
	if err != nil {
		d.log.Warn("lendo reações", "err", err)
		return
	}
	for i := range msgs {
		msgs[i].Reactions = rs[msgs[i].ID]
	}
}

func (d *Daemon) me() string {
	if id := d.cli.Store.ID; id != nil {
		return id.ToNonAD().String()
	}
	return ""
}

// react reage (ou, com emoji vazio, tira a reação) a uma mensagem.
func (d *Daemon) react(ctx context.Context, chat, msgID, emoji string) error {
	chatJID, err := types.ParseJID(chat)
	if err != nil {
		return fmt.Errorf("chat inválido: %w", err)
	}
	orig, _, err := d.st.Message(chat, msgID)
	if err != nil {
		return fmt.Errorf("mensagem não encontrada: %w", err)
	}
	if chatJID.Server == types.NewsletterServer {
		// Canal: a reação vai pelo ID de servidor da atualização.
		sids, _ := d.st.ServerIDs(chat, []string{msgID})
		sid, ok := sids[msgID]
		if !ok {
			return errors.New("essa atualização do canal é antiga demais para reagir por aqui")
		}
		if err := d.cli.NewsletterSendReaction(ctx, chatJID, types.MessageServerID(sid), emoji, ""); err != nil {
			return err
		}
		if err := d.st.SetReaction(chat, msgID, d.me(), emoji, time.Now().UnixMilli()); err != nil {
			return err
		}
		d.pushUpdate(chat, msgID)
		return nil
	}
	sender := d.cli.Store.ID.ToNonAD()
	if !orig.FromMe {
		if sender, err = types.ParseJID(orig.Sender); err != nil {
			return err
		}
	}
	if _, err := d.sendMessage(ctx, chatJID, d.cli.BuildReaction(chatJID, sender, msgID, emoji)); err != nil {
		return err
	}
	if err := d.st.SetReaction(chat, msgID, d.me(), emoji, time.Now().UnixMilli()); err != nil {
		return err
	}
	d.pushUpdate(chat, msgID)
	return nil
}
