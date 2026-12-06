package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// Outbox: o que você mandou vira na hora uma bolha local, gravada em disco
// antes de o campo limpar, e só some quando a mensagem de verdade chega. O que
// não saiu fica marcado até você tentar de novo (com o mesmo ID: não duplica),
// editar ou descartar. Nada é reenviado sozinho.

// Situações das bolhas locais (Message.Status; as de verdade são >= 0).
const (
	statusSending = -1
	statusFailed  = -2
	statusUnknown = -3
)

type (
	outDoneMsg struct {
		id  string
		msg ipc.Message // como o daemon a gravou, se respondeu
		err error
	}
	outCheckedMsg struct{ ids []string }
)

// isLocal: bolha do outbox, não uma mensagem.
func isLocal(x ipc.Message) bool { return x.Status < 0 }

// queue grava o envio no outbox e o põe na fila. false: não gravou (já
// avisou), e quem chamou deixa tudo como está.
func (m *model) queue(it outbox.Item) (tea.Cmd, bool) {
	user := m.draftUser()
	if user == "" || m.outOf != user {
		m.setFlash("ainda conectando: a conta não é conhecida; tente de novo em instantes")
		return nil, false
	}
	if it.ID == "" {
		it.ID = ipc.NewMsgID()
	}
	if ipc.TakesMsgID(it.Req.Op) {
		it.Req.MsgID = it.ID
	}
	it.TS, it.State, it.Owner = time.Now().UnixMilli(), outbox.Sending, outbox.Self()
	if it.ChatName == "" {
		it.ChatName = m.chatFor(it.Req.Chat, it.Req.Chat).Name
	}
	if err := outbox.Put(user, it); err != nil {
		m.setFlash("não deu para guardar antes de enviar: " + err.Error())
		return nil, false
	}
	m.out = append(m.out, it)
	m.ensureOutChats()
	m.showOutbox(it.Req.Chat == m.active)
	return m.pump(), true
}

// pump manda o próximo de cada fila livre: uma de textos e uma de arquivos por
// conversa, cada uma na ordem.
func (m *model) pump() tea.Cmd {
	busy := map[string]bool{}
	for _, it := range m.out {
		if m.flying[it.ID] {
			busy[queueOf(it)] = true
		}
	}
	var cmds []tea.Cmd
	for _, it := range m.out {
		q := queueOf(it)
		if it.State != outbox.Sending || m.flying[it.ID] || busy[q] {
			continue
		}
		busy[q] = true
		cmds = append(cmds, m.fly(it))
	}
	return tea.Batch(cmds...)
}

func queueOf(it outbox.Item) string {
	switch it.Req.Op {
	case ipc.OpSendFile, ipc.OpSendImage, ipc.OpSendAudio, ipc.OpSendSticker, ipc.OpSendAlbum:
		return "arquivos|" + it.Req.Chat
	}
	return "textos|" + it.Req.Chat
}

func (m *model) fly(it outbox.Item) tea.Cmd {
	if m.flying == nil {
		m.flying = map[string]bool{}
	}
	m.flying[it.ID] = true
	cli, req, id := m.cli, it.Req, it.ID
	return func() tea.Msg {
		var raw json.RawMessage
		err := cli.Call(req, &raw)
		done := outDoneMsg{id: id, err: err}
		if err == nil && req.Op != ipc.OpEdit {
			_ = json.Unmarshal(raw, &done.msg)
		}
		return done
	}
}

func (m *model) outIndex(id string) int {
	return slices.IndexFunc(m.out, func(x outbox.Item) bool { return x.ID == id })
}

// onOutDone: o daemon respondeu (ou não).
func (m *model) onOutDone(msg outDoneMsg) tea.Cmd {
	delete(m.flying, msg.id)
	i := m.outIndex(msg.id)
	if i < 0 {
		return m.pump() // já confirmada por evento, ou a conta saiu
	}
	it := m.out[i]
	if msg.err == nil {
		m.dropOut(it.ID, true)
		m.addSent(msg.msg)
		m.showOutbox(false)
		return m.pump()
	}
	it.State, it.Err = outbox.Failed, msg.err.Error()
	if ipc.Uncertain(msg.err) {
		it.State = outbox.Unknown
		it.Err = strings.TrimPrefix(it.Err, ipc.UnconfirmedPrefix)
	}
	m.setOut(i, it)
	if it.Req.Op == ipc.OpEdit && it.Req.Chat == m.active && m.fieldFree() {
		m.backToField(it)
		m.setFlash("não editou: " + it.Err)
		return m.pump()
	}
	what := "não enviou"
	if it.State == outbox.Unknown {
		what = "não confirmada"
	}
	if it.Req.Chat != m.active {
		what += " (" + it.ChatName + ")"
	}
	m.setFlash(what + ": " + it.Err)
	m.showOutbox(false)
	return m.pump()
}

// addSent põe na conversa a mensagem que o daemon devolveu, se o evento dela
// não veio (o ID já tinha saído antes).
func (m *model) addSent(msg ipc.Message) {
	if msg.ID == "" || msg.Chat != m.active || !m.msgsLoaded || m.gap ||
		slices.ContainsFunc(m.msgs, func(x ipc.Message) bool { return x.ID == msg.ID && !isLocal(x) }) {
		return
	}
	i := len(m.msgs)
	for i > 0 && (isLocal(m.msgs[i-1]) || m.msgs[i-1].TS > msg.TS) {
		i--
	}
	if i == 0 && len(m.msgs) > 0 && !m.noMoreOld {
		return // mais velha que o que está carregado
	}
	m.msgs = slices.Insert(m.msgs, i, msg)
}

// setOut troca o item na memória e no disco.
func (m *model) setOut(i int, it outbox.Item) {
	m.out[i] = it
	if err := outbox.Update(m.outOf, it); err != nil {
		m.setFlash("outbox: " + err.Error())
	}
}

// dropOut tira o item; clean apaga os arquivos temporários dele.
func (m *model) dropOut(id string, clean bool) {
	i := m.outIndex(id)
	if i < 0 {
		return
	}
	it := m.out[i]
	m.out = slices.Delete(m.out, i, i+1)
	if err := outbox.Remove(m.outOf, id); err != nil {
		m.setFlash("outbox: " + err.Error())
	}
	if clean {
		removeTemp(it)
	}
}

func removeTemp(it outbox.Item) {
	for _, p := range it.Temp {
		if isTemp(p) {
			_ = os.Remove(p)
		}
	}
}

// discardAttachment apaga o que o zapterm criou para um anexo descartado (o
// print colado e as prévias); arquivo escolhido pelo usuário não é tocado.
func discardAttachment(a *attachment) {
	for _, x := range append([]attachment{*a}, a.more...) {
		for _, p := range []string{x.path, x.preview} {
			if isTemp(p) {
				_ = os.Remove(p)
			}
		}
	}
}

// isTemp: arquivo que o próprio zapterm criou para enviar (colado, gravação).
func isTemp(p string) bool {
	base, err := paths.CacheDir()
	if err != nil || p == "" {
		return false
	}
	dir := filepath.Dir(filepath.Clean(p))
	return dir == filepath.Join(base, "paste") || dir == filepath.Join(base, "rec")
}

// noteSent: a mensagem com este ID existe; o que a esperava está confirmado.
func (m *model) noteSent(ids ...string) {
	changed := false
	for _, id := range ids {
		if m.outIndex(id) >= 0 {
			m.dropOut(id, true)
			changed = true
			continue
		}
		for i, it := range m.out {
			if !slices.Contains(it.Req.MsgIDs, id) || slices.Contains(it.Sent, id) {
				continue
			}
			it.Sent = append(slices.Clone(it.Sent), id)
			changed = true
			if len(it.Sent) == len(it.Req.MsgIDs) {
				m.dropOut(it.ID, true)
			} else {
				m.setOut(i, it)
			}
			break
		}
	}
	if changed {
		m.showOutbox(false)
	}
}

// showOutbox refaz as bolhas locais e redesenha.
func (m *model) showOutbox(toBottom bool) {
	if toBottom {
		m.msgSel = -1
	}
	m.syncOutbox()
	if toBottom {
		m.refreshMessages(true)
	} else {
		m.rerenderKeepingPlace()
	}
}

// syncOutbox põe as bolhas locais da conversa aberta no fim dela. A mensagem
// que já chegou confirma a sua.
func (m *model) syncOutbox() {
	sel := ""
	if m.msgSel >= 0 && m.msgSel < len(m.msgs) {
		sel = m.msgs[m.msgSel].ID
	}
	list := make([]ipc.Message, 0, len(m.msgs))
	var here []string
	for _, x := range m.msgs {
		if isLocal(x) {
			continue
		}
		list = append(list, x)
		if x.FromMe {
			here = append(here, x.ID)
		}
	}
	m.msgs = list
	for _, it := range slices.Clone(m.out) {
		if it.Req.Chat != m.active {
			continue
		}
		if slices.Contains(here, it.ID) {
			m.dropOut(it.ID, true)
			continue
		}
		if it.Req.Op == ipc.OpEdit && slices.ContainsFunc(list, func(x ipc.Message) bool {
			return x.ID == it.Req.Msg && x.Edited && x.Text == it.Req.Text
		}) && !m.flying[it.ID] {
			m.dropOut(it.ID, true)
			continue
		}
		for _, id := range it.Req.MsgIDs {
			if i := m.outIndex(it.ID); i >= 0 && slices.Contains(here, id) && !slices.Contains(m.out[i].Sent, id) {
				cur := m.out[i]
				cur.Sent = append(slices.Clone(cur.Sent), id)
				if len(cur.Sent) == len(cur.Req.MsgIDs) {
					m.dropOut(cur.ID, true)
				} else {
					m.setOut(i, cur)
				}
			}
		}
		i := m.outIndex(it.ID)
		if i < 0 || m.gap {
			continue
		}
		if l, ok := m.localBubble(m.out[i]); ok {
			m.msgs = append(m.msgs, l)
		}
	}
	if sel == "" {
		return
	}
	m.msgSel = slices.IndexFunc(m.msgs, func(x ipc.Message) bool { return x.ID == sel })
}

// localBubble desenha o item como mensagem. Edição a caminho não tem bolha (a
// mensagem editada está lá); a que falhou tem, para dar para recuperar.
func (m *model) localBubble(it outbox.Item) (ipc.Message, bool) {
	l := ipc.Message{ID: it.ID, Chat: it.Req.Chat, Sender: m.me, SenderName: "você", FromMe: true, TS: it.TS,
		Kind: it.Kind, Text: it.Label, Quote: it.Quote, Status: statusSending}
	switch it.State {
	case outbox.Failed:
		l.Status = statusFailed
	case outbox.Unknown:
		l.Status = statusUnknown
	}
	if it.Req.Op == ipc.OpEdit {
		l.Text = "edição: " + it.Req.Text
		return l, it.State != outbox.Sending
	}
	if n := len(it.Req.MsgIDs); n > 0 {
		l.Text = fmt.Sprintf("[álbum: %d arquivos]", n)
		if s := len(it.Sent); s > 0 {
			l.Text = fmt.Sprintf("[álbum: faltam %d de %d]", n-s, n)
		}
		if it.Text != "" && len(it.Sent) == 0 {
			l.Text += " " + it.Text
		}
	}
	return l, true
}

// outNotes: o que escrever embaixo de cada bolha local.
func (m *model) outNotes() map[string]string {
	notes := map[string]string{}
	for _, it := range m.out {
		switch it.State {
		case outbox.Failed:
			notes[it.ID] = "não enviada: " + it.Err
		case outbox.Unknown:
			notes[it.ID] = "não confirmada: " + it.Err
		}
	}
	return notes
}

// outPending: o que a lista mostra da conversa ("" = nada pendente).
func (m *model) outPending(jid string) (text string, bad bool) {
	n, sending := 0, false
	for _, it := range m.out {
		switch {
		case it.Req.Chat != jid:
		case it.State == outbox.Sending:
			sending = true
		default:
			n++
		}
	}
	switch {
	case n == 1:
		return "⚠ 1 mensagem não enviada", true
	case n > 1:
		return fmt.Sprintf("⚠ %d mensagens não enviadas", n), true
	case sending:
		return "enviando…", false
	}
	return "", false
}

// ensureOutChats: conversa que ainda não está na lista e tem envio pendente
// aparece mesmo assim.
func (m *model) ensureOutChats() {
	added := false
	for _, it := range m.out {
		if m.chatIndex(it.Req.Chat) >= 0 {
			continue
		}
		c := m.chatFor(it.Req.Chat, it.ChatName)
		c.LastTS = it.TS
		if strings.HasSuffix(c.JID, "@g.us") {
			c.Kind, c.IsGroup = "group", true
		}
		m.chats = append(m.chats, c)
		added = true
	}
	if added {
		m.sortChats()
		m.applyFilter()
	}
}

// ---------- abrir, reconectar, desconectar ----------

// loadOutbox traz do disco o que ficou de outra execução (ou do daemon). O que
// estava a caminho fica em dúvida; o de outra TUI aberta é dela.
func (m *model) loadOutbox() tea.Cmd {
	user := m.draftUser()
	if user == "" {
		return nil
	}
	if m.outOf != user {
		m.out, m.flying, m.outOf = nil, nil, user
	}
	items, err := outbox.Load(user)
	if err != nil {
		m.setFlash("outbox: " + err.Error())
		return nil
	}
	for _, it := range items {
		if m.outIndex(it.ID) >= 0 || it.Owner != outbox.Self() && outbox.Alive(it.Owner) {
			continue
		}
		if it.State == outbox.Sending {
			it.State, it.Err = outbox.Unknown, "o zapterm fechou antes da resposta"
		}
		m.out = append(m.out, it)
	}
	slices.SortStableFunc(m.out, func(a, b outbox.Item) int { return int(a.TS - b.TS) })
	m.ensureOutChats()
	m.showOutbox(false)
	return m.checkOutbox()
}

// checkOutbox pergunta ao daemon o que, do que está em dúvida, já saiu.
func (m *model) checkOutbox() tea.Cmd {
	byChat := map[string][]string{}
	for _, it := range m.out {
		if m.flying[it.ID] || it.State == outbox.Sending || !ipc.TakesMsgID(it.Req.Op) {
			continue
		}
		byChat[it.Req.Chat] = append(append(byChat[it.Req.Chat], it.ID), it.Req.MsgIDs...)
	}
	cli := m.cli
	var cmds []tea.Cmd
	for chat, ids := range byChat {
		cmds = append(cmds, func() tea.Msg {
			var sent []string
			if err := cli.Call(ipc.Request{Op: ipc.OpSentCheck, Chat: chat, Options: ids}, &sent); err != nil || len(sent) == 0 {
				return nil // sem resposta: continua em dúvida
			}
			return outCheckedMsg{sent}
		})
	}
	return tea.Batch(cmds...)
}

// forgetOutbox: a conta desconectou.
func (m *model) forgetOutbox() {
	if m.outOf == "" {
		return
	}
	for _, it := range m.out {
		removeTemp(it)
	}
	_ = outbox.Forget(m.outOf)
	m.out, m.flying, m.outOf = nil, nil, ""
	m.syncOutbox()
}

// ---------- tentar de novo, editar, descartar ----------

// selectedOut é o item da bolha local sob o cursor.
func (m *model) selectedOut() (outbox.Item, bool) {
	msg, ok := m.selectedMsg()
	if !ok || !isLocal(msg) {
		return outbox.Item{}, false
	}
	i := m.outIndex(msg.ID)
	if i < 0 {
		return outbox.Item{}, false
	}
	return m.out[i], true
}

// retryOut manda de novo, com o mesmo ID.
func (m *model) retryOut(it outbox.Item) tea.Cmd {
	i := m.outIndex(it.ID)
	if i < 0 || it.State == outbox.Sending {
		return nil
	}
	it.State, it.Err, it.Owner = outbox.Sending, "", outbox.Self()
	if err := outbox.Put(m.outOf, it); err != nil {
		m.setFlash("não deu para guardar antes de enviar: " + err.Error())
		return nil
	}
	m.out[i] = it
	m.showOutbox(false)
	return m.pump()
}

func (m *model) openOutMenu(it outbox.Item) tea.Cmd {
	if it.State == outbox.Sending {
		m.setFlash("ainda enviando")
		return nil
	}
	opts := []popOpt{{"Tentar de novo", func() tea.Cmd { return m.retryOut(it) }}}
	if editable(it) {
		opts = append(opts, popOpt{"Editar", func() tea.Cmd { return m.editOut(it) }})
	}
	opts = append(opts, popOpt{"Descartar…", func() tea.Cmd { return m.discardOut(it) }})
	m.popup = &popMenu{title: m.outNotes()[it.ID], opts: opts}
	return nil
}

func (m *model) discardOut(it outbox.Item) tea.Cmd {
	if m.flying[it.ID] || it.State == outbox.Sending {
		m.setFlash("ainda enviando")
		return nil
	}
	title := "Descartar o que não foi enviado?"
	if it.State == outbox.Unknown {
		title = "Descartar? Não se sabe se saiu."
	}
	m.popup = &popMenu{title: title, sel: 1, opts: []popOpt{
		{"Descartar", func() tea.Cmd {
			m.dropOut(it.ID, true)
			m.showOutbox(false)
			return nil
		}},
		{"Cancelar", func() tea.Cmd { return nil }},
	}}
	return nil
}

func editable(it outbox.Item) bool {
	switch it.Req.Op {
	case ipc.OpSend, ipc.OpEdit, ipc.OpSendFile, ipc.OpSendAlbum, ipc.OpSendPoll, ipc.OpSendEvent:
		return true
	}
	return false
}

// fieldFree: não há nada sendo escrito que a volta de um item apagaria.
func (m *model) fieldFree() bool {
	return strings.TrimSpace(m.input.Value()) == "" && m.attach == nil && m.replyTo == nil && m.editing == nil &&
		m.form == nil && m.rec == nil && m.recReview == nil && m.cantWrite() == ""
}

// editOut devolve o item ao campo de escrita.
func (m *model) editOut(it outbox.Item) tea.Cmd {
	switch {
	case m.flying[it.ID] || it.State == outbox.Sending:
		m.setFlash("ainda enviando")
	case !editable(it):
		m.setFlash("isso não dá para editar: tente de novo ou descarte")
	case !m.fieldFree():
		m.setFlash("o campo está ocupado: envie ou limpe o que está escrito antes")
	default:
		return m.backToField(it)
	}
	return nil
}

func (m *model) backToField(it outbox.Item) tea.Cmd {
	var cmd tea.Cmd
	switch it.Req.Op {
	case ipc.OpSendPoll:
		cmd = m.pollForm(it.Req)
	case ipc.OpSendEvent:
		cmd = m.eventForm(it.Req)
	case ipc.OpEdit:
		if it.ReplyTo == nil {
			return nil
		}
		e := *it.ReplyTo
		m.editing = &e
		m.input.SetValue(it.Text)
	case ipc.OpSendFile, ipc.OpSendAlbum:
		list := it.Req.Paths
		if it.Req.Op == ipc.OpSendFile {
			list = []string{it.Req.Path}
		}
		var left []string
		for i, p := range list {
			if i < len(it.Req.MsgIDs) && slices.Contains(it.Sent, it.Req.MsgIDs[i]) {
				continue
			}
			if _, err := os.Stat(p); err != nil {
				m.setFlash(filepath.Base(p) + " não existe mais")
				return nil
			}
			left = append(left, p)
		}
		m.setAttachments(left)
		if m.attach == nil {
			return nil
		}
		o := it.Req.Options
		m.attach.hd, m.attach.sticker, m.attach.once = slices.Contains(o, "hd"), slices.Contains(o, "sticker"), slices.Contains(o, "once")
		for i := range m.attach.more {
			m.attach.more[i].hd = m.attach.hd
		}
		for _, p := range it.Temp { // a prévia do colado vai junto
			if isTemp(p) && strings.HasSuffix(p, ".preview.png") {
				m.attach.preview = p
			}
		}
		m.input.SetValue(it.Text)
		m.replyTo = it.ReplyTo
	default:
		m.input.SetValue(it.Text)
		m.replyTo = it.ReplyTo
		m.mentioned = map[string]string{}
		for k, v := range it.Mentioned {
			m.mentioned[k] = v
		}
	}
	m.persistDrafts() // o texto está no rascunho antes de sair do outbox
	m.dropOut(it.ID, false)
	m.focus = paneChat
	m.layout()
	m.showOutbox(true)
	return cmd
}

// ---------- montar os itens ----------

// withReply põe no item a resposta citada.
func withReply(it outbox.Item, r *ipc.Message) outbox.Item {
	if r == nil {
		return it
	}
	it.Req.ReplyTo = replyRefFor(r, it.Req.Chat)
	it.Quote = &ipc.Quote{ID: r.ID, Sender: r.Sender, SenderName: r.SenderName, Text: r.Text}
	if r.FromMe {
		it.Quote.SenderName = "você"
	}
	it.ReplyTo = &ipc.Message{ID: r.ID, Chat: r.Chat, Sender: r.Sender, SenderName: r.SenderName, FromMe: r.FromMe,
		TS: r.TS, Kind: r.Kind, Text: r.Text}
	return it
}

// replyRefFor: o ID da resposta para o daemon; de outra conversa vai como
// "conversa|id".
func replyRefFor(r *ipc.Message, chat string) string {
	if r.Chat != "" && r.Chat != chat {
		return r.Chat + "|" + r.ID
	}
	return r.ID
}

// fileItem é o envio de um arquivo.
func fileItem(chat string, a attachment, caption string) outbox.Item {
	it := outbox.Item{Req: ipc.Request{Op: ipc.OpSendFile, Chat: chat, Path: a.path, Options: a.options(), Text: caption},
		Text: caption, Temp: tempsOf(a)}
	tagged := func(label string) string { return strings.TrimSpace("[" + label + "] " + caption) }
	switch ext := strings.ToLower(filepath.Ext(a.path)); {
	case a.once:
		it.Kind, it.Label = "other", "[visualização única]"
	case a.sticker:
		it.Kind, it.Label = "sticker", "[figurinha]"
	case a.image:
		it.Kind, it.Label = "image", tagged("imagem")
	case isVideoName(a.name) && ext == ".mp4":
		it.Kind, it.Label = "video", tagged("vídeo")
	default:
		it.Kind, it.Label = "document", tagged("documento: "+a.name)
	}
	return it
}

func tempsOf(list ...attachment) []string {
	var out []string
	for _, a := range list {
		for _, p := range []string{a.path, a.preview} {
			if isTemp(p) && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}
