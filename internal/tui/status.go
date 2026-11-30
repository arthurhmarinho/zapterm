package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/outbox"
)

// Seção Status (alt+r, ou o "Status" no título da lista): quem postou nas
// últimas 24 h. Ela cobre a tela inteira, menos o rodapé: à esquerda as
// pessoas, à direita o status aberto. Nada da conversa aparece nem recebe
// tecla ou clique; ao sair, tudo volta como estava (a conversa continua
// carregada por baixo). O que se publica aqui vai para a sua lista de
// contatos, então publicar e apagar sempre perguntam antes.

// statusChat é a lista dos status: nunca é conversa, e mandar algo para ela
// publicaria para todos os contatos.
const statusChat = "status@broadcast"

type statusGroup struct {
	sender, name string
	items        []ipc.Message // do mais antigo ao mais novo
	unseen       int
	mine, muted  bool
	held         string // seção mantida enquanto um status está aberto
}

// key identifica a pessoa na seleção; a sua é sempre a mesma, com ou sem
// status publicado.
func (g statusGroup) key() string {
	if g.mine {
		return "eu"
	}
	return g.sender
}

// section é em que parte da lista o grupo aparece. Com um status aberto, ela
// fica a de quando abriu: se a pessoa pulasse para "Vistos" no meio, o próximo
// deixaria de ser o próximo.
func (g statusGroup) section() string {
	switch {
	case g.mine:
		return ""
	case g.muted:
		return "Silenciados"
	case g.held != "":
		return g.held
	case g.unseen > 0:
		return "Recentes"
	}
	return "Vistos"
}

func (g statusGroup) last() int64 {
	if len(g.items) == 0 {
		return 0
	}
	return g.items[len(g.items)-1].TS
}

// firstUnseen é por onde começar a ver: o primeiro não visto, ou o primeiro.
func (g statusGroup) firstUnseen() int {
	return max(0, slices.IndexFunc(g.items, func(x ipc.Message) bool { return !x.FromMe && x.Status < 3 }))
}

type stories struct {
	groups  []statusGroup
	sel     int
	open    bool // vendo os status de groups[sel]
	idx     int
	offset  int // primeira linha visível da lista
	loading bool

	fetching map[string]bool   // mídias pedidas
	failed   map[string]string // mídia que não veio, com o erro

	wasSearching bool // a busca estava aberta: volta ao sair
}

type (
	statusesMsg    []ipc.Message
	statusErrMsg   struct{ err error }
	statusMediaMsg struct {
		id   string
		md   *ipc.Media
		err  error
		open bool // abrir no programa externo
	}
	statusDoneMsg   string   // publicou ou apagou: o aviso
	statusPickedMsg []string // arquivos escolhidos para publicar
	viewersMsg      struct{ info *ipc.MsgInfo }
	audienceMsg     struct {
		req ipc.Request
		aud ipc.Audience
	}
)

// openStatus abre a seção por cima do que houver.
func (m *model) openStatus() tea.Cmd {
	if m.rec != nil || m.recReview != nil {
		m.setFlash("termine ou descarte a gravação antes de ir para Status")
		return nil
	}
	s := &stories{loading: true, fetching: map[string]bool{}, failed: map[string]string{}}
	if m.searching {
		// Só guarda: sair devolve a busca como estava.
		s.wasSearching, m.searching = true, false
		m.search.Blur()
	}
	m.stories = s
	s.groups = groupStatuses(m.statuses, m.me)
	s.sel = min(1, len(s.groups)-1) // a primeira pessoa; "Meu status" se não há
	return tea.Batch(m.loadStatuses(), m.syncViewing())
}

// closeStatus volta ao que estava na tela antes.
func (m *model) closeStatus() tea.Cmd {
	s := m.stories
	if s == nil {
		return nil
	}
	m.stories = nil
	if s.wasSearching {
		m.searching = true
		m.input.Blur()
		m.search.Focus()
	}
	cmds := []tea.Cmd{m.syncViewing()}
	if m.active != "" && m.chatVisible() && m.activeChat.Unread > 0 {
		cmds = append(cmds, m.markRead(m.active)) // chegou enquanto você via os status
	}
	return tea.Batch(cmds...)
}

func (m *model) toggleStatus() tea.Cmd {
	if m.stories != nil {
		return m.closeStatus()
	}
	return m.openStatus()
}

// chatVisible: a conversa aberta está mesmo na sua frente.
func (m *model) chatVisible() bool { return m.termFocused && m.stories == nil }

// loadStatuses busca os status; serve também ao contador do título, então a
// falha (sem sessão, daemon velho) só aparece com a seção aberta.
func (m *model) loadStatuses() tea.Cmd {
	cli := m.cli
	return func() tea.Msg {
		var out []ipc.Message
		if err := cli.Call(ipc.Request{Op: ipc.OpStatuses}, &out); err != nil {
			return statusErrMsg{err}
		}
		return statusesMsg(out)
	}
}

// groupStatuses junta por pessoa: os seus primeiro (mesmo sem nenhum), depois
// quem tem não vistos, os vistos e os silenciados; dentro de cada parte, o
// mais recente antes.
func groupStatuses(msgs []ipc.Message, me string) []statusGroup {
	gs := []statusGroup{{sender: me, name: "Meu status", mine: true}}
	idx := map[string]int{"eu": 0}
	for _, x := range msgs {
		key := x.Sender
		if x.FromMe {
			key = "eu"
		}
		i, ok := idx[key]
		if !ok {
			i = len(gs)
			idx[key] = i
			gs = append(gs, statusGroup{sender: x.Sender, name: x.SenderName})
		}
		g := &gs[i]
		g.items = append(g.items, x)
		g.muted = g.muted || x.StatusMuted
		if !x.FromMe && x.Status < 3 {
			g.unseen++
		}
	}
	if gs[0].sender == "" && len(gs[0].items) > 0 {
		gs[0].sender = gs[0].items[0].Sender
	}
	slices.SortStableFunc(gs, func(a, b statusGroup) int {
		if d := statusRank[a.section()] - statusRank[b.section()]; d != 0 {
			return d
		}
		switch la, lb := a.last(), b.last(); {
		case la > lb:
			return -1
		case la < lb:
			return 1
		}
		return 0
	})
	return gs
}

var statusRank = map[string]int{"": 0, "Recentes": 1, "Vistos": 2, "Silenciados": 3}

// holdOrder põe os grupos novos na ordem e nas seções em que estavam; quem é
// novo entra no começo da seção dele.
func holdOrder(groups, old []statusGroup) []statusGroup {
	pos := map[string]int{}
	for i, g := range old {
		pos[g.key()] = i + 1
	}
	for i, g := range groups {
		if p := pos[g.key()]; p > 0 {
			groups[i].held = old[p-1].section()
			if groups[i].held == "Silenciados" {
				groups[i].held = ""
			}
		}
	}
	slices.SortStableFunc(groups, func(a, b statusGroup) int {
		if d := statusRank[a.section()] - statusRank[b.section()]; d != 0 {
			return d
		}
		return pos[a.key()] - pos[b.key()]
	})
	return groups
}

// closeStory fecha o status aberto e solta a ordem da lista.
func (m *model) closeStory() {
	s := m.stories
	s.open = false
	if s.sel < 0 || s.sel >= len(s.groups) {
		return
	}
	key := s.groups[s.sel].key()
	s.groups = groupStatuses(m.statuses, m.me)
	s.sel = max(0, slices.IndexFunc(s.groups, func(g statusGroup) bool { return g.key() == key }))
	m.showStatusSel()
}

// statusNew: quantas pessoas têm status que você não viu (o ●N do título).
func statusNew(groups []statusGroup) int {
	n := 0
	for _, g := range groups {
		if !g.mine && !g.muted && g.unseen > 0 {
			n++
		}
	}
	return n
}

// onStatuses troca a lista mantendo a pessoa e o status abertos, pelo ID: a
// ordem muda quando algo chega ou é visto. Se o aberto foi apagado, fica o
// vizinho; se a pessoa ficou sem nenhum, volta à lista.
func (m *model) onStatuses(msgs []ipc.Message) tea.Cmd {
	m.statuses = msgs
	groups := groupStatuses(msgs, m.me)
	m.statusNew = statusNew(groups)
	s := m.stories
	if s == nil {
		return nil
	}
	s.loading = false
	key, id, oldIdx := "", "", s.idx
	if s.sel >= 0 && s.sel < len(s.groups) {
		g := s.groups[s.sel]
		key = g.key()
		if s.open && s.idx < len(g.items) {
			id = g.items[s.idx].ID
		}
	}
	wasEmpty := len(s.groups) <= 1
	if s.open {
		groups = holdOrder(groups, s.groups)
	}
	s.groups = groups
	i := slices.IndexFunc(groups, func(g statusGroup) bool { return g.key() == key })
	if wasEmpty && !s.open && len(groups) > 1 && i <= 0 {
		i = 1 // a primeira carga: começa na primeira pessoa
	}
	if i < 0 {
		s.sel, s.idx, s.open = max(0, min(s.sel, len(groups)-1)), 0, false
		return nil
	}
	s.sel = i
	items := groups[i].items
	if !s.open {
		return nil
	}
	if len(items) == 0 {
		s.open, s.idx = false, 0
		return nil
	}
	if s.idx = slices.IndexFunc(items, func(x ipc.Message) bool { return x.ID == id }); s.idx < 0 {
		return m.showStatus(min(oldIdx, len(items)-1)) // outro no lugar: conta como visto
	}
	return nil
}

func (m *model) onStatusErr(msg statusErrMsg) {
	if m.stories == nil {
		return
	}
	m.stories.loading = false
	m.setFlash("status: " + msg.err.Error())
}

// item é o status aberto, se há um.
func (s *stories) item() (ipc.Message, bool) {
	if !s.open || s.sel < 0 || s.sel >= len(s.groups) || s.idx < 0 || s.idx >= len(s.groups[s.sel].items) {
		return ipc.Message{}, false
	}
	return s.groups[s.sel].items[s.idx], true
}

// showStatus abre o status idx da pessoa selecionada: marca visto e baixa a
// foto se precisar. Vídeo e áudio só baixam com ctrl+o.
func (m *model) showStatus(idx int) tea.Cmd {
	s := m.stories
	if s.sel < 0 || s.sel >= len(s.groups) || len(s.groups[s.sel].items) == 0 {
		return nil
	}
	g := &s.groups[s.sel]
	s.open, s.idx = true, max(0, min(idx, len(g.items)-1))
	it := &g.items[s.idx]
	var cmds []tea.Cmd
	if !it.FromMe && it.Status < 3 {
		if g.held == "" {
			g.held = g.section()
		}
		it.Status = 3
		g.unseen = max(0, g.unseen-1)
		for i := range m.statuses {
			if m.statuses[i].ID == it.ID && !m.statuses[i].FromMe {
				m.statuses[i].Status = 3
			}
		}
		m.statusNew = statusNew(s.groups)
		cmds = append(cmds, m.call(ipc.Request{Op: ipc.OpViewStatus, Chat: it.Sender, Options: []string{it.ID}}, nil, nil))
	}
	if isStill(*it) && it.Media == nil && it.HasRaw && s.failed[it.ID] == "" {
		cmds = append(cmds, m.fetchStatus(*it, false))
	}
	return tea.Batch(cmds...)
}

// isStill: foto ou figurinha, que aparece no painel depois de baixada.
func isStill(x ipc.Message) bool { return x.Kind == "image" || x.Kind == "sticker" }

func (m *model) fetchStatus(it ipc.Message, open bool) tea.Cmd {
	s := m.stories
	if s.fetching == nil {
		s.fetching, s.failed = map[string]bool{}, map[string]string{}
	}
	if s.fetching[it.ID] {
		return nil
	}
	s.fetching[it.ID] = true
	delete(s.failed, it.ID)
	cli := m.cli
	return func() tea.Msg {
		var md ipc.Media
		if err := cli.Call(ipc.Request{Op: ipc.OpMedia, Chat: it.Chat, Msg: it.ID}, &md); err != nil {
			return statusMediaMsg{id: it.ID, err: err, open: open}
		}
		return statusMediaMsg{id: it.ID, md: &md, open: open}
	}
}

func (m *model) onStatusMedia(msg statusMediaMsg) {
	s := m.stories
	if s == nil {
		return
	}
	delete(s.fetching, msg.id)
	if msg.err != nil {
		s.failed[msg.id] = msg.err.Error()
		return
	}
	for gi := range s.groups {
		for i := range s.groups[gi].items {
			if it := &s.groups[gi].items[i]; it.ID == msg.id {
				it.Media = msg.md
			}
		}
	}
	for i := range m.statuses {
		if m.statuses[i].ID == msg.id {
			m.statuses[i].Media = msg.md
		}
	}
	if msg.open {
		m.flash = ""
		if err := openExternal(msg.md.Path); err != nil {
			m.setFlash("abrir: " + err.Error())
		}
	}
}

// openStatusMedia (ctrl+o): foto, vídeo ou áudio no programa externo,
// baixando antes se preciso; texto com link, no navegador.
func (m *model) openStatusMedia() tea.Cmd {
	it, ok := m.stories.item()
	if !ok {
		return nil
	}
	if it.Kind == "text" || it.Kind == "other" {
		if u := firstURL(it.Text); u != "" {
			if err := openURL(u); err != nil {
				m.setFlash("xdg-open: " + err.Error())
			}
		}
		return nil
	}
	if it.Media != nil {
		if err := openExternal(it.Media.Path); err != nil {
			m.setFlash("abrir: " + err.Error())
		}
		return nil
	}
	if !it.HasRaw {
		m.setFlash("esse status não dá para baixar por aqui; veja no celular")
		return nil
	}
	m.setFlash("baixando…")
	return m.fetchStatus(it, true)
}

// ---------- teclado ----------

func (m *model) keyStatus(k string) tea.Cmd {
	s := m.stories
	switch k {
	case "alt+r":
		return m.closeStatus()
	case "f1", "alt+h":
		m.help = true
		return nil
	case "n":
		return m.newStatusForm()
	case "f", "alt+f":
		return m.pickStatusFile()
	case "up":
		return m.moveStatusPerson(-1)
	case "down":
		return m.moveStatusPerson(1)
	}
	if !s.open {
		switch k {
		case "esc", "ctrl+c":
			return m.closeStatus()
		case "enter", "right", "space":
			return m.openStatusPerson()
		}
		return nil
	}
	it, ok := s.item()
	if !ok {
		s.open = false
		return nil
	}
	switch k {
	case "esc", "ctrl+c", "backspace":
		m.closeStory()
	case "enter":
		if s.failed[it.ID] != "" {
			return m.fetchStatus(it, false) // tenta de novo
		}
		return m.stepStatus(1)
	case "right", "space":
		return m.stepStatus(1)
	case "left":
		return m.stepStatus(-1)
	case "r", "ctrl+r":
		if !it.FromMe {
			return m.replyStatusForm(it)
		}
	case "v":
		if it.FromMe {
			return m.loadViewers(it)
		}
	case "alt+d":
		if it.FromMe {
			m.confirmDelStatus(it)
		}
	case "ctrl+o":
		return m.openStatusMedia()
	}
	return nil
}

// moveStatusPerson anda pelas pessoas; com um status aberto, já abre o da
// próxima (pulando quem não tem nenhum).
func (m *model) moveStatusPerson(d int) tea.Cmd {
	s := m.stories
	i := s.sel + d
	for s.open && i >= 0 && i < len(s.groups) && len(s.groups[i].items) == 0 {
		i += d
	}
	if i < 0 || i >= len(s.groups) {
		return nil
	}
	s.sel = i
	m.showStatusSel()
	if s.open {
		return m.showStatus(s.groups[i].firstUnseen())
	}
	return nil
}

// openStatusPerson abre os status da pessoa escolhida; o seu, vazio, publica.
func (m *model) openStatusPerson() tea.Cmd {
	s := m.stories
	if s.sel < 0 || s.sel >= len(s.groups) {
		return nil
	}
	g := s.groups[s.sel]
	if len(g.items) == 0 {
		if g.mine {
			return m.newStatusForm()
		}
		return nil
	}
	return m.showStatus(g.firstUnseen())
}

// stepStatus: o próximo (ou anterior) status da pessoa; acabando, a próxima
// pessoa, ou a lista.
func (m *model) stepStatus(d int) tea.Cmd {
	s := m.stories
	if i := s.idx + d; i >= 0 && i < len(s.groups[s.sel].items) {
		return m.showStatus(i)
	}
	if d < 0 {
		return nil
	}
	if s.sel+1 < len(s.groups) {
		s.sel++
		m.showStatusSel()
		return m.showStatus(s.groups[s.sel].firstUnseen())
	}
	m.closeStory()
	return nil
}

// ---------- publicar, responder, apagar ----------

func (m *model) newStatusForm() tea.Cmd {
	f := m.newField("Texto", "o que você quer contar?")
	return m.openForm(&form{title: "Novo status", fields: []formField{f}, submit: func(f *form) tea.Cmd {
		text := strings.TrimSpace(f.fields[0].in.Value())
		if text == "" {
			return nil
		}
		return m.askPublish(ipc.Request{Op: ipc.OpPostStatus, Text: text})
	}})
}

func (m *model) pickStatusFile() tea.Cmd {
	return chooseFileAs("Publicar foto ou vídeo no status", true, func(paths []string) tea.Msg {
		return statusPickedMsg(paths)
	})
}

// onStatusPicked: escolheu a foto ou o vídeo; falta a legenda e confirmar.
func (m *model) onStatusPicked(paths []string) tea.Cmd {
	if m.stories == nil || len(paths) == 0 {
		return nil // saiu da seção com o seletor aberto
	}
	path := paths[0]
	if len(paths) > 1 {
		m.setFlash("um por vez: vai só " + filepath.Base(path))
	}
	f := m.newField("Legenda", "opcional")
	return m.openForm(&form{title: "Status: " + filepath.Base(path), fields: []formField{f}, submit: func(f *form) tea.Cmd {
		return m.askPublish(ipc.Request{Op: ipc.OpPostStatus, Path: path, Text: strings.TrimSpace(f.fields[0].in.Value())})
	}})
}

// askPublish pergunta ao daemon quem vai ver; a confirmação mostra.
func (m *model) askPublish(req ipc.Request) tea.Cmd {
	m.setFlash("vendo quem vai receber…")
	var aud ipc.Audience
	return m.call(ipc.Request{Op: ipc.OpAudience}, &aud, func() tea.Msg { return audienceMsg{req, aud} })
}

func audienceText(a ipc.Audience) string {
	people := fmt.Sprintf("%d pessoas", a.Count)
	if a.Count == 1 {
		people = "1 pessoa"
	}
	switch a.Kind {
	case "whitelist":
		return "só " + people + ", as escolhidas no celular"
	case "blacklist":
		return fmt.Sprintf("seus contatos, menos %d (%s)", a.Excluded, people)
	case "contacts":
		return "todos os seus contatos (" + people + ")"
	}
	return people
}

func (m *model) onAudience(msg audienceMsg) {
	m.flash = ""
	what := "este texto"
	if msg.req.Path != "" {
		what = filepath.Base(msg.req.Path)
	}
	m.popup = &popMenu{
		title: "Publicar " + what + " no seu status? Vai para " + audienceText(msg.aud) + ".",
		opts: []popOpt{
			{"Publicar", func() tea.Cmd {
				m.setFlash("publicando…")
				return m.call(msg.req, nil, func() tea.Msg { return statusDoneMsg("status publicado") })
			}},
			{"Cancelar", func() tea.Cmd { return nil }},
		},
		sel: 1,
	}
}

// replyStatusForm: a resposta vai para a conversa com a pessoa, citando o
// status, como no app.
func (m *model) replyStatusForm(it ipc.Message) tea.Cmd {
	f := m.newField("Resposta", "")
	name := firstName(it.SenderName)
	return m.openForm(&form{title: "Responder a " + name, fields: []formField{f}, submit: func(f *form) tea.Cmd {
		text := strings.TrimSpace(f.fields[0].in.Value())
		if text == "" {
			return nil
		}
		cmd, ok := m.queue(withReply(outbox.Item{Kind: "text", Label: text, Text: text, ChatName: it.SenderName,
			Req: ipc.Request{Op: ipc.OpSend, Chat: it.Sender, Text: text}}, &it))
		if !ok {
			return m.openForm(f) // nada se perde: continua aberto
		}
		m.setFlash("enviando a resposta para " + name)
		return cmd
	}})
}

func (m *model) confirmDelStatus(it ipc.Message) {
	m.popup = &popMenu{title: "Apagar este status para todos?", opts: []popOpt{
		{"Apagar", func() tea.Cmd {
			return m.call(ipc.Request{Op: ipc.OpDelStatus, Msg: it.ID}, nil,
				func() tea.Msg { return statusDoneMsg("status apagado") })
		}},
		{"Cancelar", func() tea.Cmd { return nil }},
	}, sel: 1}
}

// loadViewers (v): quem viu o seu status, pelos recibos que chegaram.
func (m *model) loadViewers(it ipc.Message) tea.Cmd {
	var info ipc.MsgInfo
	return m.call(ipc.Request{Op: ipc.OpMsgInfo, Chat: it.Chat, Msg: it.ID}, &info, func() tea.Msg { return viewersMsg{&info} })
}

func (m *model) onViewers(msg viewersMsg) {
	if m.stories == nil {
		return
	}
	who := append(slices.Clone(msg.info.Played), msg.info.Read...)
	slices.SortStableFunc(who, func(a, b ipc.Who) int { return int(b.TS - a.TS) })
	nop := func() tea.Cmd { return nil }
	var opts []popOpt
	for i, w := range who {
		if room := max(3, m.h-10); i == room-1 && len(who) > room {
			opts = append(opts, popOpt{fmt.Sprintf("… e mais %d", len(who)-i), nop})
			break
		}
		opts = append(opts, popOpt{ansi.Truncate(w.Name, 28, "…") + " · " + agoText(w.TS), nop})
	}
	title := fmt.Sprintf("👁 %d viram este status", len(who))
	switch len(who) {
	case 0:
		title, opts = "Ninguém viu ainda (ou quem viu desligou a confirmação de leitura)", []popOpt{{"Fechar", nop}}
	case 1:
		title = "👁 1 pessoa viu este status"
	}
	m.popup = &popMenu{title: title, opts: opts}
}

// ---------- mouse ----------

// clickStatus: o clique é da seção; nada chega à conversa por baixo. Na
// coluna da esquerda abre a pessoa; no painel, o terço da esquerda volta e o
// da direita avança.
func (m *model) clickStatus(g geometry, x, y int) tea.Cmd {
	s := m.stories
	if m.popup != nil || m.form != nil {
		return nil
	}
	if x < g.listW {
		if y <= g.titleY+1 {
			return m.clickTitle(x, y)
		}
		if i := m.statusAt(g, y); i >= 0 {
			s.sel = i
			m.showStatusSel()
			if len(s.groups[i].items) == 0 {
				s.open = false
				return nil
			}
			return m.openStatusPerson()
		}
		return nil
	}
	if !s.open || y >= g.footerY {
		return nil
	}
	switch px := x - g.chatX; {
	case px < 0:
	case px < g.chatW/3:
		return m.stepStatus(-1)
	case px >= g.chatW-g.chatW/3:
		return m.stepStatus(1)
	}
	return nil
}

// wheelStatus: a roda rola a lista das pessoas; no painel, não faz nada.
func (m *model) wheelStatus(g geometry, x, d int) tea.Cmd {
	if x >= g.listW || m.popup != nil || m.form != nil {
		return nil
	}
	rows := statusRows(m.stories.groups)
	m.stories.offset = max(0, min(m.stories.offset+d*itemH, rowsHeight(rows)-statusListH(g)))
	return nil
}

// ---------- coluna da esquerda ----------

const (
	statusListY = 3 // título (2 linhas) e uma vazia
	sectionsX   = 2 + avatarSmallCols + 2
)

func statusListH(g geometry) int { return max(1, g.footerY-statusListY) }

// statusRow é uma linha da lista: cabeçalho de seção (g < 0) ou pessoa.
type statusRow struct {
	head string
	g    int
	h    int
}

func statusRows(groups []statusGroup) []statusRow {
	var rows []statusRow
	prev := ""
	for i, g := range groups {
		if sec := g.section(); sec != prev && sec != "" {
			rows = append(rows, statusRow{head: sec, g: -1, h: 1})
			prev = sec
		}
		rows = append(rows, statusRow{g: i, h: itemH})
	}
	return rows
}

func rowsHeight(rows []statusRow) int {
	n := 0
	for _, r := range rows {
		n += r.h
	}
	return n
}

// showStatusSel rola a lista até a pessoa escolhida aparecer (com o cabeçalho
// da seção, se ela é a primeira dela).
func (m *model) showStatusSel() {
	s := m.stories
	if m.w == 0 {
		return
	}
	h, y := statusListH(m.geom()), 0
	rows := statusRows(s.groups)
	for i, r := range rows {
		if r.g == s.sel {
			top := y
			if i > 0 && rows[i-1].g < 0 {
				top -= rows[i-1].h
			}
			if y+r.h > s.offset+h {
				s.offset = y + r.h - h
			}
			if top < s.offset {
				s.offset = top
			}
		}
		y += r.h
	}
	s.offset = max(0, min(s.offset, y-h))
}

// statusAt: a pessoa na linha y da tela, ou -1.
func (m *model) statusAt(g geometry, y int) int {
	if y < statusListY || y >= g.footerY {
		return -1
	}
	y += m.stories.offset - statusListY
	for _, r := range statusRows(m.stories.groups) {
		if y < r.h {
			return r.g
		}
		y -= r.h
	}
	return -1
}

func (m *model) viewStatusList(g geometry) string {
	w, s := g.listW, m.stories
	h := statusListH(g)
	s.offset = max(0, min(s.offset, rowsHeight(statusRows(s.groups))-h))
	var lines []string
	y := 0
	for _, r := range statusRows(s.groups) {
		if y+r.h <= s.offset || y >= s.offset+h {
			lines = append(lines, strings.Repeat("\n", r.h-1)) // fora da vista: nem busca a foto
		} else if r.g < 0 {
			lines = append(lines, paint("  "+sText2.Render(r.head), cBgList, w))
		} else {
			lines = append(lines, m.statusItem(s.groups[r.g], r.g == s.sel, w))
		}
		y += r.h
	}
	if len(s.groups) == 1 {
		msg := "ninguém postou nas últimas 24 horas"
		if s.loading {
			msg = "carregando…"
		}
		lines = append(lines, "", paint("  "+sText2.Render(ansi.Truncate(msg, w-4, "…")), cBgList, w))
	}
	all := strings.Split(strings.Join(lines, "\n"), "\n")
	body := strings.Join(all[min(s.offset, len(all)):], "\n")
	return fitHeight(m.viewTitle(w)+"\n"+blank(cBgList, w, 1)+"\n"+fitHeight(body, cBgList, w, h), cBgList, w, g.footerY)
}

// statusItem: foto, nome com a marca de visto, "N novos · há 5 min".
func (m *model) statusItem(g statusGroup, selected bool, w int) string {
	bg := cBgList
	if selected {
		bg = cBgHover
	}
	tw := w - 1 - avatarCols - 2 - 1
	ring, nameSt, subSt := sText2.Render("○"), sText, sText2
	switch {
	case g.mine:
		ring = sText2.Render("+")
	case g.muted:
		nameSt = sText2
	case g.unseen > 0:
		ring, nameSt, subSt = sGreen.Render("●"), sText.Bold(true), sGreen
	}
	var sub string
	switch n := len(g.items); {
	case g.mine && n == 0:
		sub = "publicar: n texto · f foto"
	case g.mine:
		sub = plural(n, "publicado", "publicados") + " · " + agoText(g.last())
	case g.unseen > 0:
		sub = plural(g.unseen, "novo", "novos") + " · " + agoText(g.last())
	default:
		sub = agoText(g.last())
	}
	text := ring + " " + nameSt.Render(ansi.Truncate(oneLine(g.name), tw-2, "…")) + "\n" +
		"  " + subSt.Render(ansi.Truncate(sub, tw-2, "…")) + "\n" + fg(cDivider).Render(strings.Repeat("─", tw))
	marker := " \n \n "
	if selected {
		marker = strings.Repeat(fg(cGreen).Render("▌")+"\n", 2) + fg(cGreen).Render("▌")
	}
	name := g.name
	if g.mine {
		name = m.myName
	}
	return paint(lipgloss.JoinHorizontal(lipgloss.Top, marker, m.bigAvatar(g.sender, name), "  ", text), bg, w)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// agoText: "agora", "há 5 min", "há 3 h".
func agoText(ms int64) string {
	d := time.Since(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return "agora"
	case d < time.Hour:
		return fmt.Sprintf("há %d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("há %d h", int(d.Hours()))
	}
	return fmt.Sprintf("há %d dias", int(d.Hours()/24))
}

// ---------- seções no título ----------

// sectionTabs é a 2ª linha do título, "Conversas · Status ●N", com onde cada
// parte começa e termina (colunas da tela).
func (m *model) sectionTabs() (text string, chats, status [2]int) {
	on, off := sGreen.Bold(true), sText2
	c, s := on, off
	if m.stories != nil {
		c, s = off, on
	}
	label := "Status"
	badge := ""
	if m.statusNew > 0 {
		badge = fmt.Sprintf(" ●%d", m.statusNew)
	}
	chats = [2]int{sectionsX, sectionsX + len("Conversas")}
	status[0] = chats[1] + ansi.StringWidth(" · ")
	status[1] = status[0] + ansi.StringWidth(label+badge)
	text = c.Render("Conversas") + off.Render(" · ") + s.Render(label)
	if badge != "" {
		text += sGreen.Render(badge)
	}
	return text, chats, status
}

// viewTitle: 2 linhas, com a sua foto, o seu nome e as duas seções.
func (m *model) viewTitle(w int) string {
	name := m.myName
	if name == "" {
		name = "conectando…"
	}
	tabs, _, _ := m.sectionTabs()
	text := sBold.Render(ansi.Truncate(name, w-10, "…")) + "\n" + tabs
	av := strings.TrimSuffix(strings.Repeat(strings.Repeat(" ", avatarSmallCols)+"\n", avatarSmallRows), "\n")
	if m.me != "" {
		av = m.smallAvatar(m.me, m.myName)
	}
	return paint(lipgloss.JoinHorizontal(lipgloss.Top, "  ", av, "  ", text), cBgList, w)
}

// clickTitle: uma das seções, ou o seu nome e foto (tela Eu).
func (m *model) clickTitle(x, y int) tea.Cmd {
	if y == 1 {
		_, chats, status := m.sectionTabs()
		switch {
		case x >= chats[0] && x < chats[1]:
			return m.closeStatus()
		case x >= status[0] && x < status[1]:
			if m.stories == nil {
				return m.openStatus()
			}
			return nil
		}
	}
	if m.me != "" {
		return m.openMe()
	}
	return nil
}

// ---------- painel da direita ----------

func (m *model) viewStatus(gm geometry) string {
	w, h := gm.chatW, gm.footerY
	s := m.stories
	it, ok := s.item()
	if !ok {
		return m.viewStatusInvite(w, h)
	}
	g := s.groups[s.sel]

	lines := []string{"  " + statusBars(len(g.items), s.idx, w-4)}
	name := g.name
	if g.mine {
		name = m.myName
	}
	when := time.UnixMilli(it.TS).Format("15:04") + " · " + agoText(it.TS)
	if g.mine {
		when += fmt.Sprintf(" · 👁 %d", it.Views)
	}
	who := sBold.Render(ansi.Truncate(oneLine(g.name), max(1, w-10), "…")) + "\n" +
		sText2.Render(ansi.Truncate(when, max(1, w-10), "…"))
	head := lipgloss.JoinHorizontal(lipgloss.Top, "  ", m.smallAvatar(g.sender, name), "  ", who)
	lines = append(lines, strings.Split(head, "\n")...)
	lines = append(lines, "")

	var caption []string
	if it.Kind != "text" && it.Kind != "other" {
		if c := stripTag(it.Text); c != "" {
			caption = strings.Split(ansi.Wrap(plainText(c), max(1, w-4), " "), "\n")
			if n := max(1, h/6); len(caption) > n {
				caption = append(caption[:n-1], ansi.Truncate(caption[n-1], max(1, w-6), "")+"…")
			}
			caption = append([]string{""}, caption...)
		}
	}
	room := max(1, h-len(lines)-len(caption))
	lines = append(lines, strings.Split(m.statusBody(it, w, room), "\n")...)
	for _, c := range caption {
		lines = append(lines, lipgloss.PlaceHorizontal(w, lipgloss.Center, sText.Render(c)))
	}
	return fitHeight(strings.Join(lines, "\n"), cDefault, w, h)
}

// viewStatusInvite: nada aberto.
func (m *model) viewStatusInvite(w, h int) string {
	lines := []string{sBold.Render("Status"), "", "escolha alguém ao lado e aperte enter", "", "n  publica um texto", "f  publica uma foto ou um vídeo"}
	for i, l := range lines {
		if i > 0 {
			l = sText2.Render(ansi.Truncate(l, max(1, w-2), "…"))
		}
		lines[i] = l
	}
	block := lipgloss.JoinVertical(lipgloss.Center, lines...)
	return fitHeight(lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, block), cDefault, w, h)
}

// statusBars: uma barrinha por status; com status demais, uma só, cheia até
// onde você está.
func statusBars(n, idx, w int) string {
	if w < 1 || n < 1 {
		return ""
	}
	if n*2-1 > w {
		on := max(1, w*(idx+1)/n)
		return fg(cGreen).Render(strings.Repeat("━", on)) + fg(cDivider).Render(strings.Repeat("━", w-on))
	}
	bw := (w - (n - 1)) / n
	var bars []string
	for i := range n {
		c := cDivider
		if i <= idx {
			c = cGreen
		}
		bars = append(bars, fg(c).Render(strings.Repeat("━", bw)))
	}
	return strings.Join(bars, " ")
}

// statusBody desenha o conteúdo em exatamente w×room.
func (m *model) statusBody(it ipc.Message, w, room int) string {
	center := func(s string) string { return lipgloss.Place(w, room, lipgloss.Center, lipgloss.Center, s) }
	switch it.Kind {
	case "text", "other":
		return m.statusText(it, w, room)
	case "video":
		label := icons.play + " " + strings.TrimSpace("vídeo "+mediaDuration(it.Text)) + " · ctrl+o abre"
		pic := m.statusPicture(it, w-4, room-2)
		if pic == "" {
			return center(sText.Render(ansi.Truncate(label, max(1, w-2), "…")))
		}
		return center(lipgloss.JoinVertical(lipgloss.Center, pic, "", sText.Render(ansi.Truncate(label, max(1, w-2), "…"))))
	case "audio":
		return center(sText.Render(ansi.Truncate(icons.audio+" "+strings.TrimSpace("áudio "+mediaDuration(it.Text))+" · ctrl+o abre", max(1, w-2), "…")))
	}
	note := ""
	switch {
	case m.stories.failed[it.ID] != "":
		note = "não deu para baixar: " + m.stories.failed[it.ID] + " · enter tenta de novo"
	case it.Media == nil && !it.HasRaw:
		note = "não dá para baixar por aqui; veja no celular"
	case it.Media == nil && m.stories.fetching[it.ID]:
		note = "carregando…"
	}
	var noteLines []string
	if note != "" {
		noteLines = strings.Split(ansi.Wrap(note, max(1, w-4), " "), "\n")
	}
	if pic := m.statusPicture(it, w-4, room-len(noteLines)); pic != "" {
		return center(lipgloss.JoinVertical(lipgloss.Center, append([]string{pic}, dimAll(noteLines)...)...))
	}
	body := []string{sText.Render(ansi.Truncate(mediaLabel(it.Text), max(1, w-2), "…"))}
	return center(lipgloss.JoinVertical(lipgloss.Center, append(body, dimAll(noteLines)...)...))
}

func dimAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = sText2.Render(l)
	}
	return out
}

// statusPicture desenha a foto (ou a miniatura) no maior tamanho que cabe,
// ampliando a que for pequena.
func (m *model) statusPicture(it ipc.Message, cols, rows int) string {
	md := it.Media
	if md == nil || md.Preview == "" {
		md = it.Thumb
	}
	if md == nil || md.Preview == "" || md.Width <= 0 || md.Height <= 0 || cols < 2 || rows < 1 {
		return ""
	}
	big := *md
	if want := cols * cellW; big.Width < want {
		big.Height = big.Height * want / big.Width
		big.Width = want
	}
	return m.imgs.media(&big, cols, rows)
}

// mediaDuration tira "0:32" de "[vídeo 0:32] legenda".
func mediaDuration(text string) string {
	if d := durRe.FindStringSubmatch(strings.SplitN(text, "]", 2)[0]); d != nil {
		return d[1] + ":" + d[2]
	}
	return ""
}

// statusText: o texto no meio, com o fundo e a cor do status.
func (m *model) statusText(it ipc.Message, w, room int) string {
	text := plainText(it.Text)
	if it.Kind == "other" && strings.HasPrefix(text, "[") {
		text = otherLabel(text)
	}
	bg, fgc, colored := statusColors(it.BgArgb, it.TextArgb)
	st := lipgloss.NewStyle().Bold(true).Foreground(fgc)
	back := cDefault
	if colored {
		back = bg
	}
	body := strings.Split(ansi.Wrap(text, max(1, w-8), " "), "\n")
	if len(body) > room {
		body = append(body[:room-1], "…")
	}
	top := (room - len(body)) / 2
	out := make([]string, room)
	for i := range out {
		line := ""
		if j := i - top; j >= 0 && j < len(body) {
			line = lipgloss.PlaceHorizontal(w, lipgloss.Center, st.Render(body[j]))
		}
		out[i] = line
	}
	return paint(strings.Join(out, "\n"), back, w)
}

// statusFooter: as dicas do rodapé.
func (m *model) statusFooter() string {
	s := m.stories
	it, ok := s.item()
	switch {
	case !ok:
		return "↑/↓ pessoa · enter vê · n texto · f foto/vídeo · alt+r conversas · esc volta"
	case it.FromMe:
		return "←/→ status · ↑/↓ pessoa · v quem viu · alt+d apaga · n texto · f foto/vídeo · esc volta"
	}
	return "←/→ status · ↑/↓ pessoa · r responde · ctrl+o abre · n texto · f foto/vídeo · esc volta"
}
