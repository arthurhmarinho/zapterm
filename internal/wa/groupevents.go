package wa

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// O que acontece num grupo: entrou, saiu, virou admin, mudou o nome. Vira uma
// linha de sistema na conversa, que não conta como não lida, não notifica e
// não sobe a conversa na lista. O ID sai do próprio acontecimento: o mesmo
// aviso recebido duas vezes não duplica a linha.

// systemLine grava e mostra uma linha de sistema.
func (d *Daemon) systemLine(chat string, ts time.Time, text string) {
	if _, err := d.st.Chat(chat); err != nil {
		return // grupo que não está na lista (a comunidade em si, por exemplo)
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\n%d\n%s", chat, ts.UnixMilli(), text)))
	m := ipc.Message{ID: "sys-" + hex.EncodeToString(h[:10]), Chat: chat, TS: ts.UnixMilli(), Kind: ipc.KindSystem, Text: text}
	isNew, err := d.st.SaveMessage(m, nil, true, false)
	if err != nil {
		d.log.Warn("linha de sistema", "err", err)
		return
	}
	if isNew {
		d.srv.Broadcast(ipc.EvMessage, m)
	}
}

// isMe: o JID é seu, pelo número ou pelo LID.
func (d *Daemon) isMe(jid types.JID) bool {
	id, lid := d.cli.Store.ID, d.cli.Store.LID
	return id != nil && jid.User == id.User && jid.Server == types.DefaultUserServer ||
		lid.User != "" && jid.User == lid.User && jid.Server == types.HiddenUserServer
}

func (d *Daemon) whoName(ctx context.Context, jid types.JID) string {
	if d.isMe(jid) {
		return "você"
	}
	return strings.TrimPrefix(d.contactName(ctx, d.normalize(ctx, jid), ""), "~")
}

func (d *Daemon) whoNames(ctx context.Context, jids []types.JID) string {
	var out []string
	for i, j := range jids {
		if i == 5 && len(jids) > 6 {
			out = append(out, fmt.Sprintf("mais %d", len(jids)-i))
			break
		}
		out = append(out, d.whoName(ctx, j))
	}
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " e " + out[n-1]
	}
	return strings.Join(out, "")
}

// groupChanged esquece o que se sabia dos participantes, aqui e nas TUIs.
func (d *Daemon) groupChanged(chat string) {
	membersMu.Lock()
	delete(members, chat)
	membersMu.Unlock()
	adminMu.Lock()
	delete(adminCache, chat)
	adminGen[chat]++
	adminMu.Unlock()
	d.srv.Broadcast(ipc.EvGroup, chat)
}

func (d *Daemon) onGroupInfo(ctx context.Context, e *events.GroupInfo) {
	chat := e.JID.String()
	if e.Ephemeral != nil {
		secs := 0
		if e.Ephemeral.IsEphemeral {
			secs = int(e.Ephemeral.DisappearingTimer)
		}
		d.setChatEphemeral(chat, secs)
	}
	if e.Name != nil {
		if err := d.st.SetChatName(chat, e.Name.Name); err == nil {
			d.pushChat(chat)
		}
	}
	d.groupChanged(chat)
	for _, text := range d.groupLines(ctx, e) {
		d.systemLine(chat, e.Timestamp, text)
	}
}

// groupLines descreve a mudança, uma linha para cada coisa.
func (d *Daemon) groupLines(ctx context.Context, e *events.GroupInfo) []string {
	var actor types.JID
	who := ""
	if e.Sender != nil && !e.Sender.IsEmpty() {
		actor = d.normalize(ctx, *e.Sender)
		who = d.whoName(ctx, actor)
	}
	// own: só uma pessoa, e foi ela mesma.
	own := func(jids []types.JID) bool {
		return who == "" || len(jids) == 1 && d.normalize(ctx, jids[0]) == actor
	}
	var out []string
	add := func(s string) { out = append(out, upperFirst(s)) }
	did := func(active, passive string) {
		if who != "" {
			add(who + " " + active)
		} else {
			add(passive)
		}
	}
	plural := func(jids []types.JID, one, many string) string {
		if len(jids) > 1 {
			return many
		}
		return one
	}
	if j := e.Join; len(j) > 0 {
		switch names := d.whoNames(ctx, j); {
		case e.JoinReason == "invite":
			add(names + plural(j, " entrou", " entraram") + " pelo link de convite")
		case own(j):
			add(names + plural(j, " entrou", " entraram"))
		default:
			add(who + " adicionou " + names)
		}
	}
	if l := e.Leave; len(l) > 0 {
		if names := d.whoNames(ctx, l); own(l) {
			add(names + plural(l, " saiu", " saíram"))
		} else {
			add(who + " removeu " + names)
		}
	}
	if p := e.Promote; len(p) > 0 {
		if names := d.whoNames(ctx, p); own(p) {
			add(names + plural(p, " agora é admin", " agora são admins"))
		} else {
			add(who + " tornou admin: " + names)
		}
	}
	if p := e.Demote; len(p) > 0 {
		if names := d.whoNames(ctx, p); own(p) {
			add(names + plural(p, " deixou de ser admin", " deixaram de ser admins"))
		} else {
			add(who + " tirou de admin: " + names)
		}
	}
	if e.Name != nil {
		did("mudou o nome do grupo para “"+e.Name.Name+"”", "o nome do grupo mudou para “"+e.Name.Name+"”")
	}
	if t := e.Topic; t != nil {
		if t.TopicDeleted || t.Topic == "" {
			did("apagou a descrição do grupo", "a descrição do grupo foi apagada")
		} else {
			did("mudou a descrição do grupo", "a descrição do grupo mudou")
		}
	}
	if a := e.Announce; a != nil {
		if a.IsAnnounce {
			did("mudou o grupo: só admins mandam mensagens", "só admins mandam mensagens")
		} else {
			did("mudou o grupo: todos mandam mensagens", "todos mandam mensagens")
		}
	}
	if l := e.Locked; l != nil {
		if l.IsLocked {
			did("mudou o grupo: só admins editam os dados", "só admins editam os dados do grupo")
		} else {
			did("mudou o grupo: todos editam os dados", "todos editam os dados do grupo")
		}
	}
	return out
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// groupPhotoLine: a foto do grupo mudou (events.Picture).
func (d *Daemon) groupPhotoLine(ctx context.Context, e *events.Picture) {
	if e.JID.Server != types.GroupServer {
		return
	}
	verb, passive := "mudou a foto do grupo", "a foto do grupo mudou"
	if e.Remove {
		verb, passive = "removeu a foto do grupo", "a foto do grupo foi removida"
	}
	text := passive
	if !e.Author.IsEmpty() {
		text = d.whoName(ctx, e.Author) + " " + verb
	}
	d.systemLine(e.JID.String(), e.Timestamp, upperFirst(text))
}

// onJoinedGroup: você entrou, foi adicionado ou criou um grupo: ele aparece
// na lista na hora, mesmo sem mensagem.
func (d *Daemon) onJoinedGroup(ctx context.Context, e *events.JoinedGroup) {
	chat := e.JID.String()
	if e.IsParent { // a comunidade em si não é conversa
		_ = d.st.PutCommunity(chat, e.Name)
		return
	}
	if c, err := d.st.Chat(chat); err != nil || c.LastTS == 0 {
		if err := d.st.UpsertChat(chat, e.Name, true, time.Now().UnixMilli(), c.Unread); err != nil {
			d.log.Warn("grupo novo", "err", err)
			return
		}
	} else if e.Name != "" {
		_ = d.st.SetChatName(chat, e.Name)
	}
	if e.IsEphemeral {
		_, _ = d.st.SetEphemeral(chat, int(e.DisappearingTimer))
	}
	if !e.LinkedParentJID.IsEmpty() {
		_ = d.st.SetGroupParent(chat, e.LinkedParentJID.String(), e.IsDefaultSubGroup)
	}
	d.groupChanged(chat)
	text := "Você entrou no grupo"
	switch {
	case e.Sender != nil && d.isMe(d.normalize(ctx, *e.Sender)):
		if e.Type == "new" {
			text = "Você criou o grupo"
		}
	case e.Sender != nil && !e.Sender.IsEmpty() && e.Reason != "invite":
		text = upperFirst(d.whoName(ctx, *e.Sender)) + " adicionou você"
	}
	d.systemLine(chat, time.Now().Truncate(time.Minute), text)
	d.pushChat(chat)
}

// ---------- canais ----------

func (d *Daemon) onNewsletterJoin(e *events.NewsletterJoin) {
	chat := e.ID.String()
	if v := e.ViewerMeta; v != nil {
		d.setChannelMuted(chat, v.Mute == types.NewsletterMuteOn)
	}
	if c, err := d.st.Chat(chat); err == nil && c.LastTS > 0 {
		d.pushChat(chat)
		return
	}
	if err := d.addChannelChat(chat, e.ThreadMeta.Name.Text); err != nil {
		d.log.Warn("canal seguido no celular", "err", err)
	}
}

func (d *Daemon) onNewsletterLeave(e *events.NewsletterLeave) {
	if err := d.st.DeleteChat(e.ID.String()); err != nil {
		d.log.Warn("canal deixado no celular", "err", err)
		return
	}
	d.srv.Broadcast(ipc.EvReload, nil)
}

func (d *Daemon) onNewsletterMute(e *events.NewsletterMuteChange) {
	d.setChannelMuted(e.ID.String(), e.Mute == types.NewsletterMuteOn)
	d.pushChat(e.ID.String())
}

// ---------- avisos da conta ----------

var banReasons = map[events.TempBanReason]string{
	events.TempBanSentToTooManyPeople:    "mensagens demais para quem não tem o seu número",
	events.TempBanBlockedByUsers:         "muita gente bloqueou você",
	events.TempBanCreatedTooManyGroups:   "grupos demais com quem não tem o seu número",
	events.TempBanSentTooManySameMessage: "a mesma mensagem para gente demais",
	events.TempBanBroadcastList:          "mensagens demais em lista de transmissão",
}

func banNote(e *events.TemporaryBan) string {
	reason := banReasons[e.Code]
	if reason == "" {
		reason = fmt.Sprintf("código %d", int(e.Code))
	}
	note := "O WhatsApp bloqueou este número por um tempo (" + reason + ")."
	if e.Expire > 0 {
		h := int(e.Expire.Round(time.Minute).Minutes())
		note += fmt.Sprintf(" Volta em %d h %02d min.", h/60, h%60)
	}
	return note
}

// banJitter é a folga somada ao fim do bloqueio antes de reconectar.
var banJitter = func() time.Duration { return 5*time.Second + time.Duration(rand.Int64N(int64(25*time.Second))) }

const replacedNote = "Outra cópia do zapterm (ou o WhatsApp Web) assumiu esta sessão. Feche a outra e reinicie o daemon (zapterm daemon)."

func connectFailureNote(e *events.ConnectFailure) string {
	note := fmt.Sprintf("O WhatsApp recusou a conexão (código %d", int(e.Reason))
	if e.Message != "" {
		note += ": " + e.Message
	}
	return note + ")."
}

const outdatedNote = "Esta versão do zapterm ficou velha para o WhatsApp: atualize o zapterm."

// setNote mostra um aviso fixo nas TUIs até voltar a conectar.
func (d *Daemon) setNote(note string) {
	d.mu.Lock()
	d.status.Note = note
	d.mu.Unlock()
	d.setStatus("offline")
}
