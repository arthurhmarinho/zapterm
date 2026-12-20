package wa

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"

	"github.com/arthurhmarinho/zapterm/internal/avatar"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
)

// notifier decide quando notificar; quem mostra é o desktop (D-Bus). Cada
// chat tem uma única notificação, substituída a cada mensagem nova, com a
// contagem desde a última vez que você olhou.
type notifier struct {
	mu      sync.Mutex
	ids     map[string]uint32 // chat -> id da notificação no servidor
	pending map[string]int    // chat -> mensagens desde que você olhou
	viewing map[uint64]string // conexão da TUI -> chat aberto com foco

	reactIDs map[string]uint32 // chat -> notificação de reação mostrada
}

func newNotifier() *notifier {
	return &notifier{ids: map[string]uint32{}, pending: map[string]int{}, viewing: map[uint64]string{}, reactIDs: map[string]uint32{}}
}

// reset esquece o que esperava para notificar (depois de desconectar).
func (n *notifier) reset() {
	n.mu.Lock()
	n.pending = map[string]int{}
	n.mu.Unlock()
}

// setViewing registra o chat que uma TUI está mostrando com o terminal em
// foco ("" = nenhum). Olhar o chat zera a contagem dele.
func (n *notifier) setViewing(conn uint64, chat string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if chat == "" {
		delete(n.viewing, conn)
		return
	}
	n.viewing[conn] = chat
	delete(n.pending, chat)
}

// anyViewing: alguma TUI está aberta e em foco.
func (n *notifier) anyViewing() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.viewing) > 0
}

func (n *notifier) isViewing(chat string) bool {
	for _, c := range n.viewing {
		if c == chat {
			return true
		}
	}
	return false
}

// mayNotify: silenciado ou arquivado no celular não notifica (arquivado conta
// como silenciado, como no app com "manter conversas arquivadas"), a não ser
// que te marquem (evenMuted). Trancada no celular, nem o nome aparece.
func (d *Daemon) mayNotify(ctx context.Context, chat types.JID, evenMuted bool) bool {
	if !d.cfg.Privacy.Notifications || d.st.IsLocked(chat.String()) {
		return false
	}
	s := d.chatSettings(ctx, chat)
	return !s.Archived && (evenMuted || !s.MutedUntil.After(time.Now()))
}

// show mostra a notificação no servidor do D-Bus (ou no falso dos testes).
func (d *Daemon) show(chat, title, body, icon string, replaces uint32, extra ...string) (uint32, error) {
	switch {
	case d.showFn != nil:
		return d.showFn(chat, title, body, icon, replaces, extra...)
	case d.desk == nil:
		return 0, errors.New("sem servidor de notificações no D-Bus")
	}
	return d.desk.show(chat, title, body, icon, replaces, extra...)
}

// notifyIcon é a foto do chat; sem foto, o círculo com as iniciais do nome,
// como na lista da TUI.
func (d *Daemon) notifyIcon(ctx context.Context, chat, name string) string {
	if av, err := d.avatar(ctx, chat); err == nil && av != nil {
		return av.Preview
	}
	return avatar.File(chat, name)
}

// notifyReaction: alguém reagiu a uma mensagem sua. Não entra na contagem de
// mensagens novas da conversa, e cada conversa tem uma notificação dessas.
func (d *Daemon) notifyReaction(chat, msgID, sender, pushName, emoji string) {
	jid, err := types.ParseJID(chat)
	if err != nil || isStatusJID(jid) || jid.Server == types.NewsletterServer {
		return
	}
	m, _, err := d.st.Message(chat, msgID)
	if err != nil || !m.FromMe {
		return // só às suas
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if !d.mayNotify(ctx, jid, false) {
		return
	}
	n := d.notif
	n.mu.Lock()
	viewing, prev := n.isViewing(chat), n.reactIDs[chat]
	n.mu.Unlock()
	if viewing {
		return
	}
	who, err := types.ParseJID(sender)
	if err != nil {
		return
	}
	name := strings.TrimPrefix(d.contactName(ctx, who, pushName), "~")
	body := name + " reagiu " + emoji + " à sua mensagem"
	if !d.cfg.Privacy.NotifyPreview {
		body = "Nova reação" // [privacy] notify_preview = false
	}
	c, err := d.st.Chat(chat)
	if err != nil {
		return
	}
	d.decorate(ctx, &c)
	id, err := d.show(chat, c.Name, body, d.notifyIcon(ctx, chat, c.Name), prev)
	if err != nil {
		d.log.Warn("notificação de reação", "err", err)
		return
	}
	n.mu.Lock()
	n.reactIDs[chat] = id
	n.mu.Unlock()
}

// notify devolve o id da notificação mostrada (0 = nenhuma). extra são
// ações a mais (pares chave, rótulo).
func (d *Daemon) notify(m ipc.Message, chat types.JID, chatName string, extra ...string) uint32 {
	if chat.Server == types.NewsletterServer {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if !d.mayNotify(ctx, chat, m.MentionsMe && d.cfg.Privacy.NotifyMentions) {
		return 0
	}

	n := d.notif
	n.mu.Lock()
	if n.isViewing(m.Chat) {
		n.mu.Unlock()
		return 0
	}
	n.pending[m.Chat]++
	if snd := d.cfg.Interface.NotifySound; snd != "" {
		go playSound(snd)
	}
	count := n.pending[m.Chat]
	prevID := n.ids[m.Chat]
	n.mu.Unlock()

	title := chatName
	body := m.Text
	if chat.Server == types.GroupServer {
		body = m.SenderName + ": " + body
	}
	if !d.cfg.Privacy.NotifyPreview {
		body = "Nova mensagem" // [privacy] notify_preview = false
	}
	if count > 1 {
		title = fmt.Sprintf("%s · %d mensagens novas", chatName, count)
	}
	body = strings.NewReplacer(mentionOpen, "", mentionClose, "").Replace(body)
	if r := []rune(body); len(r) > 200 {
		body = string(r[:199]) + "…"
	}

	// Foto do chat (de quem mandou, ou do grupo), ou as iniciais.
	id, err := d.show(m.Chat, title, body, d.notifyIcon(ctx, chat.String(), chatName), prevID, extra...)
	if err != nil {
		d.log.Warn("notificação", "err", err)
		return 0
	}
	n.mu.Lock()
	n.ids[m.Chat] = id
	n.mu.Unlock()
	return id
}

// openFromNotification: clicou na notificação. Com uma TUI aberta, ela
// abre o chat e põe a janela em foco; sem nenhuma, abre um terminal novo já
// nesse chat.
func (d *Daemon) openFromNotification(chat string) {
	if d.srv.Clients() > 0 {
		d.srv.Broadcast(ipc.EvOpen, ipc.Open{Chat: chat})
		return
	}
	if err := d.openTerminal("ZAPTERM_OPEN=" + chat); err != nil {
		d.log.Warn("abrindo o zapterm pela notificação", "err", err)
	}
}

// replyFromNotification envia o texto digitado na própria notificação e
// marca o chat como lido (você respondeu, então viu).
func (d *Daemon) replyFromNotification(chat, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := ipc.NewMsgID()
	_, err := d.once(ctx, chat, id, func(ctx context.Context) (any, error) { return d.send(ctx, chat, text, "", nil) })
	if err != nil {
		d.log.Warn("resposta pela notificação", "err", err)
		d.keepReply(chat, id, text, err)
		return
	}
	d.notif.mu.Lock()
	delete(d.notif.pending, chat)
	d.notif.mu.Unlock()
	_ = d.markRead(ctx, chat)
}

// keepReply: a resposta não saiu. Fica no outbox da conta, para tentar de novo
// ou voltar ao campo na conversa, e a notificação avisa com o texto.
func (d *Daemon) keepReply(chat, id, text string, cause error) {
	if errors.Is(cause, errStatusSend) || strings.TrimSpace(text) == "" {
		return
	}
	user, _, _ := strings.Cut(d.me(), "@")
	it := outbox.Item{ID: id, Req: ipc.Request{Op: ipc.OpSend, Chat: chat, Text: text, MsgID: id}, State: outbox.Failed,
		Err: cause.Error(), TS: time.Now().UnixMilli(), Kind: "text", Label: text, Text: text}
	if ipc.Uncertain(cause) {
		it.State = outbox.Unknown
	}
	c, err := d.st.Chat(chat)
	if err != nil {
		c = ipc.Chat{JID: chat}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	d.decorate(ctx, &c)
	it.ChatName = c.Name
	title, where := "Não enviada para "+c.Name, "Abra a conversa para tentar de novo: "
	if it.State == outbox.Unknown {
		title = "Não se sabe se saiu para " + c.Name
	}
	if err := outbox.Put(user, it); err != nil {
		d.log.Warn("guardando a resposta que não saiu", "err", err)
		where = "" // só aqui: o texto inteiro vai na notificação
	} else {
		d.srv.Broadcast(ipc.EvOutbox, chat)
	}
	n := d.notif
	n.mu.Lock()
	prev := n.ids[chat]
	n.mu.Unlock()
	nid, err := d.show(chat, title, where+text, d.notifyIcon(ctx, chat, c.Name), prev)
	if err != nil {
		d.log.Warn("notificação", "err", err)
		return
	}
	n.mu.Lock()
	n.ids[chat] = nid
	n.mu.Unlock()
}

// playSound toca o som da notificação ([interface] notify_sound).
func playSound(path string) {
	for _, player := range []string{"pw-play", "paplay", "aplay"} {
		if _, err := exec.LookPath(player); err == nil {
			_ = exec.Command(player, path).Run()
			return
		}
	}
}
