package wa

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/store"
)

// Status (stories): ficam no banco como mensagens da conversa
// status@broadcast, que não aparece na lista, e vencem em 24 h como as
// temporárias. Visto = Status 3 na mensagem.

const (
	statusChat = store.StatusChat
	statusTTL  = 24 * time.Hour
)

// errStatusSend: mandar algo para status@broadcast publica para a lista toda
// de contatos. Só o código deste arquivo pode.
var errStatusSend = errors.New("isso publicaria no seu status; use a seção Status")

// isStatusJID: a lista dos status, com qualquer aparelho.
func isStatusJID(jid types.JID) bool { return jid.ToNonAD() == types.StatusBroadcastJID }

// sendMessage é o envio de tudo que não é status: recusa a lista dos status.
func (d *Daemon) sendMessage(ctx context.Context, jid types.JID, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
	if isStatusJID(jid) {
		return whatsmeow.SendResponse{}, errStatusSend
	}
	return d.rawSend(ctx, jid, msg)
}

// publishStatus é o único caminho até a lista dos status.
func (d *Daemon) publishStatus(ctx context.Context, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
	return d.rawSend(ctx, types.StatusBroadcastJID, msg)
}

// rawSend fala com o WhatsApp (ou com o falso dos testes). Só sendMessage e
// publishStatus o chamam.
func (d *Daemon) rawSend(ctx context.Context, jid types.JID, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
	if d.sendFn != nil {
		resp, err := d.sendFn(ctx, jid, msg)
		return resp, unconfirmed(err)
	}
	var extra whatsmeow.SendRequestExtra
	extra.ID = msgIDOf(ctx)
	resp, err := d.cli.SendMessage(ctx, jid, msg, extra)
	return resp, unconfirmed(err)
}

// statusOpAllowed: com Chat nos status, só baixar a mídia e ver quem viu.
func statusOpAllowed(req ipc.Request) bool {
	jid, err := types.ParseJID(strings.TrimSpace(req.Chat))
	if err != nil || !isStatusJID(jid) {
		return true
	}
	return req.Op == ipc.OpMedia || req.Op == ipc.OpMsgInfo
}

// pushStatuses avisa as TUIs de que os status mudaram (chegou, saiu, foi
// visto, alguém viu o seu), juntando as rajadas.
func (d *Daemon) pushStatuses() {
	d.statusMu.Lock()
	defer d.statusMu.Unlock()
	if d.statusTimer != nil {
		return
	}
	d.statusTimer = d.afterFunc(statusPushDelay, "status", func() {
		d.statusMu.Lock()
		d.statusTimer = nil
		d.statusMu.Unlock()
		d.srv.Broadcast(ipc.EvStatuses, nil)
	})
}

const statusPushDelay = 200 * time.Millisecond

// markStatusSeen grava que os status foram vistos e avisa, se mudou algo.
func (d *Daemon) markStatusSeen(ids []string) error {
	n, err := d.st.MarkStatusSeen(ids)
	if err == nil && n > 0 {
		d.pushStatuses()
	}
	return err
}

// onStatusReceipt: recibo de status. Seu = visto em outro aparelho; dos
// outros = quem viu o seu. Nada disso mexe em conversa.
func (d *Daemon) onStatusReceipt(ctx context.Context, e *events.Receipt) {
	if e.IsFromMe {
		switch e.Type {
		case types.ReceiptTypeRead, types.ReceiptTypeReadSelf, types.ReceiptTypePlayed, types.ReceiptTypePlayedSelf:
			if err := d.markStatusSeen(e.MessageIDs); err != nil {
				d.log.Warn("status visto no celular", "err", err)
			}
		}
		return
	}
	status := receiptStatus(e.Type)
	if status == 0 {
		return
	}
	user := d.normalize(ctx, e.Sender).String()
	for _, id := range e.MessageIDs {
		_ = d.st.AddReceipt(statusChat, id, user, status, e.Timestamp.UnixMilli())
	}
	if err := d.st.SetStatus(statusChat, e.MessageIDs, status); err != nil {
		d.log.Warn("recibo de status", "err", err)
	}
	d.pushStatuses()
}

// statuses: os status das últimas 24 h, do mais antigo ao mais novo.
func (d *Daemon) statuses(ctx context.Context) ([]ipc.Message, error) {
	msgs, err := d.st.Messages(statusChat, 500, 0)
	if err != nil {
		return nil, err
	}
	out := msgs[:0]
	for _, m := range msgs {
		if m.Kind != "revoked" {
			out = append(out, m)
		}
	}
	d.fillSenders(ctx, out)
	d.fillThumbs(out)
	d.fillStatus(ctx, out)
	return out, nil
}

// viewStatus marca como vistos os status ids de sender (manda o "visto"
// se [privacy] read_receipts deixa).
func (d *Daemon) viewStatus(ctx context.Context, sender string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	who, err := types.ParseJID(sender)
	if err != nil {
		return err
	}
	if d.cfg.Privacy.ReadReceipts {
		mids := make([]types.MessageID, len(ids))
		for i, id := range ids {
			mids[i] = id
		}
		if err := d.cli.MarkRead(ctx, mids, time.Now(), types.StatusBroadcastJID, who); err != nil {
			d.log.Warn("status visto", "err", err)
		}
	}
	return d.markStatusSeen(ids)
}

// fillStatus completa os status: cores do texto, quem viu os seus e se a
// pessoa está silenciada.
func (d *Daemon) fillStatus(ctx context.Context, msgs []ipc.Message) {
	views, err := d.st.StatusViews()
	if err != nil {
		d.log.Warn("quem viu os status", "err", err)
	}
	muted := map[string]bool{}
	if list, err := d.st.StatusMuted(); err == nil {
		for _, j := range list {
			muted[j] = true
			// O número pode ter ficado conhecido depois de silenciar o LID.
			if jid, err := types.ParseJID(j); err == nil {
				muted[d.normalize(ctx, jid).String()] = true
			}
		}
	}
	for i := range msgs {
		m := &msgs[i]
		if m.FromMe {
			m.Views = views[m.ID]
		}
		m.StatusMuted = !m.FromMe && muted[m.Sender]
		if m.Kind != "text" || !m.HasRaw {
			continue
		}
		_, raw, err := d.st.Message(m.Chat, m.ID)
		var pm waE2E.Message
		if err != nil || proto.Unmarshal(raw, &pm) != nil {
			continue
		}
		m.BgArgb = pm.GetExtendedTextMessage().GetBackgroundArgb()
		m.TextArgb = pm.GetExtendedTextMessage().GetTextArgb()
	}
}

// onStatusMute: silenciou (ou voltou a ver) os status de alguém no celular.
func (d *Daemon) onStatusMute(ctx context.Context, e *events.UserStatusMute) {
	muted := e.Action.GetMuted()
	names := []string{d.normalize(ctx, e.JID).String()}
	if !muted {
		// Pode estar gravado pelo outro nome da pessoa (número ou LID).
		names = append(names, e.JID.ToNonAD().String())
		if pn, err := types.ParseJID(names[0]); err == nil && pn.Server == types.DefaultUserServer {
			names = d.avatarJIDs(ctx, pn)
		}
	}
	changed := false
	for _, n := range names {
		c, err := d.st.SetStatusMuted(n, muted)
		if err != nil {
			d.log.Warn("status silenciado", "err", err)
		}
		changed = changed || c
	}
	if changed {
		d.pushStatuses()
	}
}

// audience diz quem recebe o que você publicar, pela privacidade de status
// escolhida no celular (a mesma conta que o whatsmeow faz ao enviar).
func (d *Daemon) audience(ctx context.Context) (*ipc.Audience, error) {
	get := d.audienceFn
	if get == nil {
		get = d.cli.GetStatusPrivacy
	}
	list, err := get(ctx)
	if err != nil {
		return nil, fmt.Errorf("consultando quem vê os seus status: %w", err)
	}
	if len(list) == 0 {
		return nil, errors.New("o WhatsApp não disse quem vê os seus status")
	}
	p := list[0] // a primeira é a que vale
	a := &ipc.Audience{Kind: string(p.Type)}
	if p.Type == types.StatusPrivacyTypeWhitelist {
		a.Count = len(p.List)
		return a, nil
	}
	out := map[types.JID]bool{}
	if p.Type == types.StatusPrivacyTypeBlacklist {
		a.Excluded = len(p.List)
		for _, j := range p.List {
			out[j] = true
		}
	}
	contacts, err := d.cli.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return nil, err
	}
	for jid, c := range contacts {
		if c.FullName != "" && !out[jid] {
			a.Count++
		}
	}
	return a, nil
}

// postStatus publica um status: só texto (com fundo verde), ou a foto ou o
// vídeo MP4 em path, com text de legenda.
func (d *Daemon) postStatus(ctx context.Context, text, path string) error {
	text = strings.TrimSpace(text)
	var msg *waE2E.Message
	m := ipc.Message{Kind: "text", Text: text}
	cache := func(string) {}
	switch mt := fileMime(path); {
	case path == "" && text == "":
		return errors.New("status vazio")
	case path == "":
		msg = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:           proto.String(text),
			BackgroundArgb: proto.Uint32(0xFF128C7E),
			TextArgb:       proto.Uint32(0xFFFFFFFF),
			Font:           waE2E.ExtendedTextMessage_SYSTEM.Enum(),
		}}
	case strings.HasPrefix(mt, "image/") && mt != "image/svg+xml":
		im, full, err := d.prepareImage(ctx, path, text, false)
		if err != nil {
			return err
		}
		msg = &waE2E.Message{ImageMessage: im}
		m.Kind, m.Text = "image", tag("imagem", text)
		cache = func(id string) { cacheSentImage(id, full) }
	case mt == "video/mp4":
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		if st.Size() > maxFileBytes {
			return errors.New("arquivo maior que 2 GB")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		vm, err := d.prepareVideo(ctx, path, text, data)
		if err != nil {
			return err
		}
		msg = &waE2E.Message{VideoMessage: vm}
		m.Kind, m.Text = "video", tag(fmt.Sprintf("vídeo %d:%02d", vm.GetSeconds()/60, vm.GetSeconds()%60), text)
		cache = func(id string) { cacheSentFile(id, mt, filepath.Base(path), data) }
	default:
		return errors.New("o status aceita foto ou vídeo MP4")
	}
	resp, err := d.publishStatus(ctx, msg)
	if err != nil {
		return err
	}
	raw, _ := proto.Marshal(msg)
	m.ID, m.Chat, m.Sender, m.SenderName, m.FromMe = resp.ID, statusChat, d.me(), "você", true
	m.TS, m.Expires = resp.Timestamp.UnixMilli(), resp.Timestamp.Add(statusTTL).UnixMilli()
	cache(resp.ID)
	if _, err = d.st.SaveMessage(m, raw, true, false); err == nil {
		d.applyPending(ctx, m.Chat, m.ID)
		d.pushStatuses()
	}
	return err
}

// deleteStatus apaga um status seu para todos.
func (d *Daemon) deleteStatus(ctx context.Context, id string) error {
	m, _, err := d.st.Message(statusChat, id)
	switch {
	case err != nil:
		return errors.New("status não encontrado")
	case !m.FromMe:
		return errors.New("só dá para apagar os seus status")
	case m.Kind == "revoked":
		return nil
	}
	if _, err := d.publishStatus(ctx, d.cli.BuildRevoke(types.StatusBroadcastJID, types.EmptyJID, id)); err != nil {
		return err
	}
	d.applyRevoke(statusChat, id, true)
	return nil
}
