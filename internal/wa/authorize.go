package wa

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/store"
)

// Edição e remoção recebidas. Quem diz que pode mudar uma mensagem é o
// WhatsApp (o remetente do evento), nunca a chave que vem dentro da mudança:
// ela é escrita por quem manda e só serve para dizer qual é o alvo.

// verdict é a resposta de mayChange.
type verdict int

const (
	deny verdict = iota
	allow
	askAdmin // depende de quem é admin do grupo, e isso ainda não se sabe
)

// mayChange é a única regra de quem muda o quê: e é a mudança recebida e m a
// mensagem que ela quer mudar. Não fala com a rede.
func (d *Daemon) mayChange(ctx context.Context, e *events.Message, m ipc.Message, raw []byte, removal bool) verdict {
	switch {
	case ownLine(m):
		return deny // linha do zapterm: só ele mexe
	case isAddOption(e.Message):
		// Qualquer participante, se a enquete deixa e não terminou.
		if pollOpen(raw, e.Info.Timestamp) {
			return allow
		}
		return deny
	case e.SourceWebMsg != nil:
		return allow // histórico: vem do seu celular, que já conferiu
	case d.sameAuthor(ctx, e, m):
		return allow
	case !removal || e.Info.Chat.Server != types.GroupServer:
		return deny
	}
	admins, ok := cachedAdmins(e.Info.Chat.ToNonAD().String())
	switch {
	case !ok:
		return askAdmin
	case d.isAdmin(ctx, e, admins):
		return allow
	}
	return deny
}

// sameAuthor: quem manda a mudança é quem escreveu a mensagem.
func (d *Daemon) sameAuthor(ctx context.Context, e *events.Message, m ipc.Message) bool {
	if e.Info.Chat.Server == types.NewsletterServer {
		// Canal: só os donos publicam, e tudo vem em nome do canal (o que você
		// publicou por aqui está gravado como seu).
		return e.Info.IsFromMe || e.Info.Sender.ToNonAD() == e.Info.Chat.ToNonAD()
	}
	if e.Info.IsFromMe || m.FromMe {
		return e.Info.IsFromMe && m.FromMe
	}
	author, err := types.ParseJID(m.Sender)
	if err != nil || author.User == "" {
		return false
	}
	mine := d.identities(ctx, author)
	for _, j := range d.senderIdentities(ctx, e) {
		for _, k := range mine {
			if j == k {
				return true
			}
		}
	}
	return false
}

func (d *Daemon) isAdmin(ctx context.Context, e *events.Message, admins map[string]bool) bool {
	for _, j := range d.senderIdentities(ctx, e) {
		if admins[j] {
			return true
		}
	}
	return false
}

// senderIdentities: quem mandou, pelo número e pelo LID.
func (d *Daemon) senderIdentities(ctx context.Context, e *events.Message) []string {
	out := d.identities(ctx, e.Info.Sender)
	if !e.Info.SenderAlt.IsEmpty() {
		out = append(out, d.identities(ctx, e.Info.SenderAlt)...)
	}
	if e.Info.IsFromMe {
		if id := d.cli.Store.ID; id != nil {
			out = append(out, id.ToNonAD().String())
		}
		if lid := d.cli.Store.LID; lid.User != "" {
			out = append(out, lid.ToNonAD().String())
		}
	}
	return out
}

// identities: os nomes conhecidos da mesma pessoa (número e LID).
func (d *Daemon) identities(ctx context.Context, jid types.JID) []string {
	jid = jid.ToNonAD()
	if jid.User == "" {
		return nil
	}
	out := []string{jid.String()}
	pn := d.normalize(ctx, jid)
	if pn != jid {
		out = append(out, pn.String())
	}
	if pn.Server == types.DefaultUserServer {
		if lid, err := d.cli.Store.LIDs.GetLIDForPN(ctx, pn); err == nil && !lid.IsEmpty() {
			out = append(out, lid.ToNonAD().String())
		}
	}
	return out
}

// changeOf diz qual mensagem a mudança recebida quer mudar; removal: é "apagar
// para todos". target "" = não é uma mudança.
func changeOf(m *waE2E.Message) (target string, removal bool) {
	if s := m.GetSecretEncryptedMessage(); s != nil {
		if !secretEdits[s.GetSecretEncType()] {
			return "", false
		}
		return s.GetTargetMessageKey().GetID(), false
	}
	pm := m.GetProtocolMessage()
	switch {
	case pm == nil:
	case pm.GetType() == waE2E.ProtocolMessage_REVOKE:
		return pm.GetKey().GetID(), true
	case pm.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT:
		return pm.GetKey().GetID(), false
	}
	return "", false
}

// receivedChange trata uma edição ou remoção recebida.
func (d *Daemon) receivedChange(ctx context.Context, e *events.Message, live bool) {
	target, _ := changeOf(e.Message)
	if target == "" {
		return
	}
	d.changeMu.Lock()
	defer d.changeMu.Unlock()
	d.changeLocked(ctx, e, d.normalize(ctx, e.Info.Chat).String(), target, live)
}

// changeLocked exige changeMu: entre procurar a mensagem e guardar a mudança
// que chegou antes dela, ninguém pode gravá-la e achar a fila vazia.
func (d *Daemon) changeLocked(ctx context.Context, e *events.Message, chat, target string, live bool) {
	_, removal := changeOf(e.Message)
	m, raw, err := d.st.Message(chat, target)
	if errors.Is(err, sql.ErrNoRows) || err == nil && m.Kind == ipc.KindWaiting && !removal {
		d.keepChange(e, chat, target)
		return
	}
	if err != nil {
		d.log.Error("mudança recebida", "err", err)
		return
	}
	if m.Kind == "revoked" {
		return // apagada é definitivo
	}
	switch d.mayChange(ctx, e, m, raw, removal) {
	case allow:
		d.applyChange(ctx, e, m, raw, live)
	case askAdmin:
		d.waitForAdmins(e, chat, target)
	default:
		d.log.Debug("mudança recusada: não é de quem escreveu", "chat", chat, "id", target)
	}
}

// applyChange aplica a mudança, já autorizada.
func (d *Daemon) applyChange(ctx context.Context, e *events.Message, m ipc.Message, raw []byte, live bool) {
	if _, removal := changeOf(e.Message); removal {
		d.applyRevoke(m.Chat, m.ID, live)
		return
	}
	if e.Message.GetSecretEncryptedMessage() != nil {
		d.applySecret(ctx, e, m, raw, live)
		return
	}
	d.applyEdit(m, raw, e.Message.GetProtocolMessage().GetEditedMessage(), e.Info.Timestamp, live)
}

// changeTS é o instante da mudança, em segundos cheios como o do servidor, e
// nunca no futuro: um relógio adiantado não trava as próximas edições.
func changeTS(ts time.Time) int64 {
	if now := time.Now(); ts.After(now) {
		ts = now
	}
	return ts.Truncate(time.Second).UnixMilli()
}

// applyEdit troca o conteúdo da mensagem.
func (d *Daemon) applyEdit(m ipc.Message, oldRaw []byte, content *waE2E.Message, ts time.Time, live bool) bool {
	merged := mergeEdit(oldRaw, content)
	kind, text := describe(merged)
	if kind == "" {
		return false
	}
	raw, err := proto.Marshal(merged)
	if err != nil {
		d.log.Error("edição", "err", err)
		return false
	}
	ok, err := d.st.EditMessage(m.Chat, m.ID, kind, text, raw, changeTS(ts))
	if err != nil {
		d.log.Error("gravando edição", "err", err)
		return false
	}
	if !ok {
		return false
	}
	d.dropStaleMedia(m.Chat, m.ID, oldRaw, merged)
	if live {
		d.pushChanged(m.Chat, m.ID)
	}
	return true
}

// applyRevoke apaga o conteúdo da mensagem, com tudo o que veio dela.
func (d *Daemon) applyRevoke(chat, id string, live bool) {
	ok, err := d.st.RevokeMessage(chat, id)
	if err != nil {
		d.log.Error("apagando mensagem", "err", err)
		return
	}
	if !ok {
		return
	}
	d.dropMedia(chat, id)
	if live {
		d.pushChanged(chat, id)
	}
}

// pushChanged avisa as TUIs de que a mensagem mudou.
func (d *Daemon) pushChanged(chat, id string) {
	if chat == statusChat {
		d.pushStatuses()
		return
	}
	d.pushUpdate(chat, id)
	d.pushChat(chat)
}

// ---------- mudança antes da mensagem ----------

func (d *Daemon) keepChange(e *events.Message, chat, target string) {
	if strings.HasPrefix(target, "call-") || strings.HasPrefix(target, "sys-") {
		return // linhas do zapterm nunca mudam por mensagem recebida
	}
	p, err := pendingOf(e, chat, target)
	if err == nil {
		err = d.st.AddPendingChange(p)
	}
	if err != nil {
		d.log.Warn("guardando mudança", "err", err)
	}
}

func pendingOf(e *events.Message, chat, target string) (store.PendingChange, error) {
	msg, err := proto.Marshal(e.Message)
	return store.PendingChange{Chat: chat, Target: target, Event: e.Info.ID, RawChat: e.Info.Chat.String(),
		Sender: e.Info.Sender.String(), SenderAlt: e.Info.SenderAlt.String(), FromMe: e.Info.IsFromMe,
		TS: e.Info.Timestamp.UnixMilli(), Msg: msg}, err
}

// pendingEvent refaz o acontecimento guardado.
func pendingEvent(p store.PendingChange) (*events.Message, error) {
	var msg waE2E.Message
	if err := proto.Unmarshal(p.Msg, &msg); err != nil {
		return nil, err
	}
	e := &events.Message{Message: &msg}
	var err error
	if e.Info.Chat, err = types.ParseJID(p.RawChat); err != nil {
		return nil, err
	}
	if e.Info.Sender, err = types.ParseJID(p.Sender); err != nil {
		return nil, err
	}
	if p.SenderAlt != "" {
		e.Info.SenderAlt, _ = types.ParseJID(p.SenderAlt)
	}
	e.Info.ID, e.Info.IsFromMe, e.Info.Timestamp = p.Event, p.FromMe, time.UnixMilli(p.TS)
	e.Info.IsGroup = e.Info.Chat.Server == types.GroupServer
	return e, nil
}

// applyPending aplica o que chegou antes da mensagem, agora que ela está no
// banco. Não avisa as TUIs. Devolve true se havia algo.
func (d *Daemon) applyPending(ctx context.Context, chat, id string) bool {
	d.changeMu.Lock()
	defer d.changeMu.Unlock()
	list, err := d.st.TakePendingChanges(chat, id)
	if err != nil {
		d.log.Warn("mudanças pendentes", "err", err)
	}
	for _, p := range list {
		e, err := pendingEvent(p)
		if err != nil {
			continue
		}
		d.changeLocked(ctx, e, chat, id, false)
	}
	return len(list) > 0
}

// resumeChanges retoma, ao subir, as remoções que esperavam saber quem é admin.
func (d *Daemon) resumeChanges(ctx context.Context) {
	keys, err := d.st.PendingTargets()
	if err != nil {
		d.log.Warn("mudanças pendentes", "err", err)
	}
	for _, k := range keys {
		if d.applyPending(ctx, k[0], k[1]) {
			d.pushChanged(k[0], k[1])
		}
	}
}

// ---------- remoção por admin, sem saber quem é admin ----------

// adminRetry: quando consultar o grupo. Trocado nos testes.
var adminRetry = []time.Duration{0, 2 * time.Second, 10 * time.Second, 30 * time.Second}

const adminWaitMax = 200 // remoções à espera, por grupo

type waitingRemoval struct {
	e            *events.Message
	chat, target string
}

// waitForAdmins guarda a remoção e consulta o grupo fora do handler. Pode
// terminar depois de outras mudanças da mesma mensagem sem atrapalhar: apagada
// é definitivo e, se a remoção não vale, nada muda. Exige changeMu.
func (d *Daemon) waitForAdmins(e *events.Message, chat, target string) {
	if len(d.adminWait[chat]) >= adminWaitMax {
		d.log.Warn("remoções demais à espera dos admins", "chat", chat)
		return
	}
	d.keepChange(e, chat, target) // se o daemon sair no meio, retoma ao subir
	if d.adminWait == nil {
		d.adminWait = map[string][]waitingRemoval{}
	}
	first := len(d.adminWait[chat]) == 0
	d.adminWait[chat] = append(d.adminWait[chat], waitingRemoval{e, chat, target})
	if first {
		d.goSafe("admins do grupo", func() { d.resolveAdmins(chat) })
	}
}

// resolveAdmins consulta o grupo e decide as remoções à espera.
func (d *Daemon) resolveAdmins(chat string) {
	var admins map[string]bool
	var err error
	for _, wait := range adminRetry {
		time.Sleep(wait)
		if admins, err = d.queryAdmins(chat); err == nil {
			break
		}
	}
	ctx := context.Background()
	d.changeMu.Lock()
	defer d.changeMu.Unlock()
	list := d.adminWait[chat]
	delete(d.adminWait, chat)
	if err != nil {
		d.log.Warn("não deu para saber quem é admin: nada foi apagado", "chat", chat, "remoções", len(list), "err", err)
	}
	for _, w := range list {
		if p, perr := pendingOf(w.e, w.chat, w.target); perr == nil {
			_ = d.st.DropPendingChange(p)
		}
		if err != nil {
			continue
		}
		m, _, merr := d.st.Message(w.chat, w.target)
		if merr == nil && !ownLine(m) && d.isAdmin(ctx, w.e, admins) {
			d.applyRevoke(w.chat, w.target, true)
		}
	}
}

var errGroupChanged = errors.New("o grupo mudou durante a consulta")

// queryAdmins consulta quem é admin; se o grupo mudou no meio, é erro (a
// resposta pode ser a velha).
func (d *Daemon) queryAdmins(chat string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, fresh, err := d.groupEntry(ctx, chat)
	switch {
	case err != nil:
		return nil, err
	case !fresh:
		return nil, errGroupChanged
	}
	return c.admins, nil
}
