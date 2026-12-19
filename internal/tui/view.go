package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// geometry concentra as coordenadas da tela, usadas pelo desenho e pelo
// clique do mouse. Mudou o layout, muda aqui.
type geometry struct {
	listW, chatX, chatW int
	titleY, searchY     int
	chipsY, archRowY    int // archRowY = -1 sem a linha "Arquivadas"
	itemsY, listRows    int
	headerH, vpY, vpH   int
	extraY, extraH      int // painel de resposta/anexo acima da escrita
	inputY, inputH      int
	fieldW              int // largura do texto na caixa de escrita
	stickerBtnX         int // botões dentro da caixa de escrita
	clipBtnX            int
	micBtnX             int
	btnsW               int // largura dos botões, com os espaços antes de cada um
	footerY             int
}

const headerH = 3

func (m *model) geom() geometry {
	g := geometry{}
	g.listW = listWidth(m.w)
	g.chatX = g.listW + 1 // uma coluna de divisor
	g.chatW = m.w - g.chatX
	g.footerY = m.h - 1

	// título com sua foto (2 linhas), caixa de busca (3), filtros, vazia
	g.titleY, g.searchY, g.chipsY = 0, 2, 5
	g.archRowY = -1
	g.itemsY = 7
	if m.showArchivedRow() {
		g.archRowY = 7
		g.itemsY = 9
	}
	g.listRows = max(0, (g.footerY-g.itemsY)/itemH)

	g.inputH = m.input.Height() + 2
	g.inputY = g.footerY - g.inputH
	// Caixa: borda+espaço, "❯ ", texto, botões (figurinha, clipe e microfone;
	// os ícones em texto são mais largos), espaço+borda.
	stickW, clipW := ansi.StringWidth(icons.sticker), ansi.StringWidth(icons.attach)
	g.btnsW = 2 + stickW + 2 + clipW + 2 + ansi.StringWidth(icons.mic)
	g.fieldW = max(10, g.chatW-6-g.btnsW)
	g.stickerBtnX = g.chatX + 2 + 2 + g.fieldW + 2
	g.clipBtnX = g.stickerBtnX + stickW + 2
	g.micBtnX = g.clipBtnX + clipW + 2
	g.extraH = m.extraHeight()
	g.extraY = g.inputY - g.extraH
	g.headerH = headerH
	g.vpY = headerH + m.pinBarH()
	g.vpH = max(1, g.extraY-g.vpY)
	return g
}

func (m *model) listRows() int { return m.geom().listRows }

// Célula da grade de figurinhas: imagem 10×5 dentro de uma borda.
const stickCellW, stickCellH = 12, 7

func (m *model) stickPerRow() int { return max(1, (m.geom0chatW()-2)/(stickCellW+1)) }

func (m *model) geom0chatW() int { return m.w - listWidth(m.w) - 1 }

func (m *model) extraHeight() int {
	switch {
	case m.rec != nil, m.recReview != nil:
		return 3
	case m.mention.open:
		return len(m.mention.list) + 2
	case m.emoji.open:
		return len(m.emoji.list) + 2
	case m.slash.open:
		return len(m.slash.list) + 2
	case m.form != nil:
		return m.formHeight()
	case m.voting != nil:
		return m.pollPanelHeight()
	case m.finding != nil:
		return 3
	case m.reacting:
		return 3
	case m.editing != nil:
		return 4
	case m.picking:
		return 1 + 2*stickCellH
	case m.attach != nil && m.attach.image:
		return m.attachRows() + 3
	case m.attach != nil:
		return 4
	case m.replyTo != nil:
		return 4
	}
	return 0
}

func (m *model) attachRows() int { return 12 }

func (m *model) layout() {
	if m.w == 0 {
		return
	}
	g := m.geom()
	m.input.SetWidth(g.fieldW)
	m.search.SetWidth(max(10, g.listW-10))
	m.vp.SetWidth(g.chatW)
	m.vp.SetHeight(g.vpH)
	m.scrollList()
}

// ---------- view ----------

func (m *model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.ReportFocus = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = m.title()
	v.BackgroundColor = cBgList
	if m.w < 70 || m.h < 16 {
		v.SetContent("janela pequena demais para o zapterm")
		return v
	}
	if m.status == "pairing" {
		v.SetContent(m.viewLogin())
		return v
	}
	if m.viewing != nil {
		v.SetContent(m.viewPhoto())
		return v
	}
	if m.help {
		v.SetContent(m.viewHelp())
		return v
	}
	g := m.geom()

	var left string
	if m.stories != nil {
		left = m.viewStatusList(g)
	} else {
		left = m.viewList(g)
	}
	divider := paint(strings.TrimSuffix(strings.Repeat(fg(cDivider).Render("│")+"\n", g.footerY), "\n"), cBgList, 1)
	var right string
	if m.stories != nil {
		right = m.viewStatus(g)
	} else if m.meOpen {
		right = m.viewMe(g)
	} else if m.chans != nil {
		right = m.viewChannelDir(g)
	} else if m.galleryShown() {
		right = m.viewGallery(g)
	} else if m.active == "" {
		right = m.viewEmpty(g)
	} else if m.profileOpen && m.gallery != nil {
		right = m.viewGallery(g)
	} else if m.profileOpen {
		right = m.viewProfile(g)
	} else {
		parts := []string{m.viewHeader(g)}
		if m.pinBarH() > 0 {
			parts = append(parts, m.viewPinBar(g.chatW))
		}
		parts = append(parts, fitHeight(m.vp.View(), cBgChat, g.chatW, g.vpH))
		if g.extraH > 0 {
			parts = append(parts, m.viewExtra(g))
		}
		parts = append(parts, m.viewInput(g))
		right = strings.Join(parts, "\n")
	}
	screen := lipgloss.JoinHorizontal(lipgloss.Top, left, divider, right) + "\n" + m.viewFooter()
	if m.menu != nil {
		pop := m.viewChatMenu()
		y := max(1, min(g.itemsY+(m.cursor-m.offset)*itemH, m.h-lipgloss.Height(pop)-2))
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen),
			lipgloss.NewLayer(pop).X(4).Y(y).Z(1)).Render()
	}
	if m.qrView != "" && m.stories == nil {
		pop := m.qrView
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen),
			lipgloss.NewLayer(pop).X(max(0, (m.w-lipgloss.Width(pop))/2)).Y(max(0, (m.h-lipgloss.Height(pop))/2)).Z(2)).Render()
	}
	if m.msgInfo != nil && m.stories == nil {
		pop := m.viewMsgInfo()
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen),
			lipgloss.NewLayer(pop).X(g.listW+6).Y(m.popupY(g, lipgloss.Height(pop))).Z(1)).Render()
	}
	if m.form != nil && m.formFloats() {
		// Painel estreito: o formulário avança sobre a lista, sem sair da tela.
		pop := m.viewMeForm(m.floatW())
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen),
			lipgloss.NewLayer(pop).X(max(0, min(g.listW+3, m.w-lipgloss.Width(pop)))).Y(max(1, g.footerY-lipgloss.Height(pop)-1)).Z(1)).Render()
	}
	if m.popup != nil {
		pop := m.viewPopup()
		x, y := g.listW+6, m.popupY(g, lipgloss.Height(pop))
		if m.stories != nil {
			y = max(1, min(4, m.h-lipgloss.Height(pop)-2)) // a conversa por baixo não decide
		}
		x = max(0, min(x, m.w-lipgloss.Width(pop))) // tela estreita: não sai da borda
		screen = lipgloss.NewCompositor(lipgloss.NewLayer(screen),
			lipgloss.NewLayer(pop).X(x).Y(y).Z(1)).Render()
	}
	v.SetContent(screen)

	// Cursor real do terminal no campo em uso.
	switch {
	case m.stories != nil:
		// seção Status: sem cursor
	case m.searching:
		if c := m.search.Cursor(); c != nil {
			c.Position.X += 6 // margem, borda, espaço, lupa, dois espaços
			c.Position.Y += g.searchY + 1
			v.Cursor = c
		}
	case m.meOpen && m.form == nil:
		// tela Eu: sem cursor
	case m.active != "" && m.cantWrite() == "":
		if c := m.input.Cursor(); c != nil {
			c.Position.X += g.chatX + 4 // borda, espaço e prompt
			c.Position.Y += g.inputY + 1
			v.Cursor = c
		}
	}
	return v
}

// formFloats: sem o rodapé da conversa na tela, o formulário flutua.
func (m *model) formFloats() bool {
	return m.active == "" || m.meOpen || m.stories != nil || m.chans != nil || m.galleryShown()
}

// floatW é a largura do formulário que flutua.
func (m *model) floatW() int { return max(m.geom0chatW()-4, min(60, m.w-2)) }

func (m *model) title() string {
	n := m.tabCount(tabUnread)
	if n == 0 {
		return "zapterm"
	}
	return fmt.Sprintf("zapterm (%d)", n)
}

// ---------- coluna da esquerda ----------

func (m *model) viewList(g geometry) string {
	w := g.listW
	var rows []string

	// Título em 2 linhas: sua foto, seu nome e as seções (ou "← Arquivadas")
	if m.archived {
		rows = append(rows, paint("  "+sText.Render(icons.back)+"  "+sBold.Render("Arquivadas"), cBgList, w), blank(cBgList, w, 1))
	} else {
		rows = append(rows, m.viewTitle(w))
	}

	// Busca: caixa com borda arredondada, como a de escrita.
	field := m.search.View()
	if !m.searching && m.searchQuery() == "" {
		field = sText2.Render("Pesquisar conversa")
	}
	icon := sText2.Render(icons.search)
	border := cText2
	if m.searching {
		icon, border = sGreen.Render(icons.search), cGreen
	}
	boxW := w - 2 // uma coluna de margem de cada lado
	inner := boxW - 4
	line := icon + "  " + ansi.Truncate(field, inner-3, "…")
	line += strings.Repeat(" ", max(0, inner-ansi.StringWidth(line)))
	search := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).
		Padding(0, 1).Render(line)
	rows = append(rows, paint(lipgloss.JoinHorizontal(lipgloss.Top, " ", search), cBgList, w))

	// Filtros: texto simples; o ativo em destaque e sublinhado.
	if m.archived {
		rows = append(rows, paint("  "+sText2.Render("Conversas arquivadas · esc volta"), cBgList, w))
	} else {
		labels, _ := m.chipLabels()
		var tabs []string
		for i, l := range labels {
			if i == m.tab && m.searchQuery() == "" {
				tabs = append(tabs, sGreen.Bold(true).Underline(true).Render(l))
			} else {
				tabs = append(tabs, sText2.Render(l))
			}
		}
		rows = append(rows, paint("  "+strings.Join(tabs, "  "), cBgList, w))
	}
	if m.searchQuery() != "" && m.offset < len(m.list) && m.isContactEntry(m.list[m.offset]) {
		rows = append(rows, paint("  "+sText2.Render("Contatos"), cBgList, w)) // a seção passa do topo
	} else {
		rows = append(rows, blank(cBgList, w, 1))
	}

	// Linha "Arquivadas"
	if g.archRowY >= 0 {
		_, unread := m.archivedUnread()
		count := ""
		if unread > 0 {
			count = sGreen.Render(fmt.Sprint(unread))
		}
		label := "   " + sText2.Render(icons.archive) + "    " + sText.Render("Arquivadas")
		gap := max(1, w-lipgloss.Width(label)-lipgloss.Width(count)-2)
		rows = append(rows, paint(label+strings.Repeat(" ", gap)+count, cBgList, w), blank(cBgList, w, 1))
	}

	// Chats
	for i := m.offset; i < min(len(m.list), m.offset+g.listRows); i++ {
		c := m.list[i]
		sel := i == m.cursor && (m.focus == paneList || c.JID == m.active)
		pend, bad := m.outPending(c.JID)
		item := renderChatItem(c, w, sel, m.bigAvatar(c.JID, c.Name), m.typingText(c.JID, false), m.draftText(c.JID), pend, bad)
		if i+1 < len(m.list) && m.contactsHead(i+1) {
			item = withSection(item, "Contatos", w)
		}
		rows = append(rows, item)
	}
	if len(m.list) == 0 {
		msg := "Nenhuma conversa aqui"
		if m.searchQuery() != "" {
			msg = "Nenhum chat encontrado"
		}
		rows = append(rows, paint("  "+sText2.Render(msg), cBgList, w))
	}
	return fitHeight(strings.Join(rows, "\n"), cBgList, w, g.footerY)
}

// withSection escreve o nome da próxima seção no divisor do item.
func withSection(item, name string, w int) string {
	lines := strings.Split(item, "\n")
	last := len(lines) - 1
	lead := ansi.Truncate(lines[last], 1+avatarCols+2, "")
	label := "── " + sText2.Render(name) + " "
	rest := strings.Repeat("─", max(0, w-1-avatarCols-3-lipgloss.Width(label)))
	lines[last] = paint(lead+"\x1b[m"+fg(cDivider).Render(label)+fg(cDivider).Render(rest), cBgList, w)
	return strings.Join(lines, "\n")
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// chipLabels devolve os rótulos das pílulas e onde cada uma começa.
// chipLabels devolve os rótulos dos filtros e onde cada um começa. Usa
// os nomes completos se couberem na largura da lista; senão, os curtos.
func (m *model) chipLabels() ([]string, []int) {
	short := [numTabs]string{"Tudo", "N.lidas", "Grupos", "Canais", "★", "☰"}
	tiny := [numTabs]string{"Tudo", "NL", "Gr", "Can", "★", "☰"}
	full := tabNames
	if l := m.listByID(m.listID); l != nil && m.tab == tabLists {
		// Lista escolhida: o filtro mostra o nome dela.
		full[tabLists] = "☰ " + ansi.Truncate(l.Name, 12, "…")
		short[tabLists] = "☰ " + ansi.Truncate(l.Name, 8, "…")
		tiny[tabLists] = "☰ " + ansi.Truncate(l.Name, 5, "…")
	}
	width := listWidth(m.w) - 2
	for _, names := range [][numTabs]string{full, short, tiny} {
		var labels []string
		var starts []int
		x := 2 // margem
		for i, n := range names {
			if i == tabLists && len(m.lists) == 0 {
				break // sem listas no celular, o ☰ não ocupa espaço (é o último)
			}
			l := n
			if i != tabAll && i != tabChannels && i != tabStarred {
				if c := m.tabCount(i); c > 0 {
					l += fmt.Sprintf(" %d", c)
				}
			}
			labels = append(labels, l)
			starts = append(starts, x)
			x += lipgloss.Width(l) + 2
		}
		if x-2 <= width || names == tiny {
			return labels, starts
		}
	}
	return nil, nil
}

func (m *model) chipAt(x int) int {
	labels, starts := m.chipLabels()
	for i := range labels {
		if x >= starts[i] && x < starts[i]+lipgloss.Width(labels[i]) {
			return i
		}
	}
	return -1
}

// ---------- coluna da direita ----------

func (m *model) viewEmpty(g geometry) string {
	h := g.footerY
	lines := []string{
		lipgloss.NewStyle().Foreground(cGreen).Bold(true).Render("zapterm"),
		"",
		sText2.Render("WhatsApp no terminal"),
		"",
		sText2.Render(icons.search + "  ctrl+p pesquisa um chat"),
		sText2.Render(icons.attach + "  ctrl+v cola um print para enviar"),
		sText2.Render(icons.reply + "  ctrl+r responde a mensagem selecionada"),
		sText2.Render(icons.photo + "  ctrl+o abre foto, vídeo ou documento"),
	}
	block := lipgloss.JoinVertical(lipgloss.Center, lines...)
	top := max(0, (h-len(lines))/2)
	var out []string
	for range top {
		out = append(out, "")
	}
	for _, l := range strings.Split(block, "\n") {
		out = append(out, lipgloss.PlaceHorizontal(g.chatW, lipgloss.Center, l))
	}
	return fitHeight(paint(strings.Join(out, "\n"), cBgPanel, g.chatW), cBgPanel, g.chatW, h)
}

func (m *model) viewHeader(g geometry) string {
	c := m.activeChat
	sub := map[string]string{"dm": "conversa", "group": "grupo", "channel": "canal"}[c.Kind]
	if c.Muted {
		sub += " · silenciado"
	}
	if c.Archived {
		sub += " · arquivado"
	}
	if c.Ephemeral > 0 {
		sub += " · temporárias: " + ephemeralLabel(c.Ephemeral)
	}
	if c.Restricted {
		sub += " · restrita: o contato limitou aparelhos conectados"
	}
	subSt := sText2
	switch p := m.presence[c.JID]; {
	case m.typingText(c.JID, true) != "":
		sub, subSt = m.typingText(c.JID, true), sGreen
	case p != nil && p.online != nil && *p.online:
		sub, subSt = "online", sGreen
	case p != nil && p.lastSeen > 0:
		sub = "visto por último " + lastSeenText(p.lastSeen)
	}
	tw := g.chatW - avatarCols - 6
	button := m.callButtons()
	if button != "" {
		tw -= ansi.StringWidth(button) + 2
		sub = ansi.Truncate(sub, max(1, tw), "…")
	}
	text := "\n" + sText.Render(ansi.Truncate(oneLine(c.Name), tw, "…")) + "\n" + subSt.Render(sub)
	row := lipgloss.JoinHorizontal(lipgloss.Top, "  ", m.bigAvatar(c.JID, c.Name), "  ", text)
	head := fitHeight(paint(row, cBgPanel, g.chatW), cBgPanel, g.chatW, headerH)
	if button == "" {
		return head
	}
	// O botão fica à direita, na linha do nome.
	lines := strings.Split(head, "\n")
	x := g.chatW - ansi.StringWidth(button) - 2
	lines[callButtonY] = ansi.Truncate(lines[callButtonY], x, "") + paint(button+"  ", cBgPanel, g.chatW-x)
	return strings.Join(lines, "\n")
}

// callButtonY é a linha do cabeçalho com o botão de ligar.
const callButtonY = 1

// viewExtra: citação da resposta ou prévia do print colado, acima da
// barra de escrita.
func (m *model) viewExtra(g geometry) string {
	w := g.chatW
	if m.picking {
		return fitHeight(m.viewStickers(w), cDefault, w, g.extraH)
	}
	if m.mention.open {
		return fitHeight("\n"+m.viewMentions(w), cDefault, w, g.extraH)
	}
	if m.voting != nil {
		return fitHeight(m.viewPoll(w), cDefault, w, g.extraH)
	}
	if m.emoji.open {
		return fitHeight("\n"+m.viewEmoji(w), cDefault, w, g.extraH)
	}
	if m.slash.open {
		return fitHeight("\n"+m.viewSlash(), cDefault, w, g.extraH)
	}
	if m.form != nil {
		return fitHeight(m.viewForm(w), cDefault, w, g.extraH)
	}
	if m.finding != nil {
		return fitHeight(m.viewFind(w), cDefault, w, g.extraH)
	}
	if e := m.editing; e != nil {
		q := quoteBlock(&ipc.Quote{Sender: e.Sender, SenderName: "Editando mensagem  (enter salva · esc cancela)",
			Text: e.Text}, w-12, cDefault)
		return fitHeight(paint("\n"+lipgloss.JoinHorizontal(lipgloss.Top, "    ", q), cDefault, w), cDefault, w, g.extraH)
	}
	if m.reacting {
		var opts []string
		for i, e := range m.reactChoices() {
			opts = append(opts, sText2.Render(fmt.Sprint(i+1))+" "+e)
		}
		label, hint := sText.Render("Reagir:"), "0 tira a sua · digite para buscar outro · esc fecha"
		if m.reactQuery != "" {
			label = sText.Render("Reagir:") + " " + sGreen.Render(m.reactQuery+"▏")
			hint = "número ou enter (o 1º) reage · esc limpa"
			if len(opts) == 0 {
				opts = []string{sText2.Render("nenhum emoji com esse nome")}
			}
		}
		line := "  " + label + "  " + strings.Join(opts, "   ") + "    " + sText2.Render(hint)
		return fitHeight("\n"+line, cDefault, w, g.extraH)
	}
	if r := m.rec; r != nil {
		state, hint := fg(cDanger).Render(icons.rec+" gravando"), "p pausa"
		if r.cur == nil {
			state, hint = sText2.Render(icons.pause+" pausada"), "p continua"
		}
		line := "  " + state + " " + sText.Render(fmtDur(r.seconds())) + recDest(r.recTo) + "   " +
			sText2.Render(hint+" · enter envia · espaço para e ouve · esc descarta")
		return fitHeight("\n"+line, cDefault, w, g.extraH)
	}
	if rv := m.recReview; rv != nil {
		state := icons.play + " ouvir"
		if p := m.play; p != nil && p.id == "rec-review" {
			state = icons.pause + " " + fmtDur(int(p.pos)) + " / " + fmtDur(rv.seconds)
			if p.paused {
				state = icons.play + " " + fmtDur(int(p.pos)) + " / " + fmtDur(rv.seconds)
			}
		}
		line := "  " + sGreen.Render(icons.audio+" áudio gravado") + " " + sText.Render(fmtDur(rv.seconds)) + recDest(rv.recTo) + "   " +
			sText.Render(state) + "   " + sText2.Render("espaço ouve · enter envia · esc descarta")
		return fitHeight("\n"+line, cDefault, w, g.extraH)
	}
	if a := m.attach; a != nil {
		hint := sText2.Render("escreva uma legenda e aperte enter · esc cancela")
		if opts := m.attachHint(); opts != "" {
			hint += sText2.Render(" · ") + opts
		}
		if n := len(a.more); n > 0 {
			hint = sGreen.Render(fmt.Sprintf("+%d arquivo(s)", n)) + sText2.Render(" · ") + hint
		}
		if !a.image {
			icon := icons.doc
			switch strings.ToLower(filepath.Ext(a.name)) {
			case ".mp4", ".mkv", ".webm", ".mov":
				icon = icons.video
			case ".mp3", ".ogg", ".m4a", ".opus", ".wav", ".flac":
				icon = icons.audio
			}
			line := "  " + sText.Render(icon+"  "+ansi.Truncate(a.name, w-30, "…")) + "  " + sText2.Render(humanSize(a.size))
			return fitHeight(paint("\n"+line+"\n  "+hint, cDefault, w), cDefault, w, g.extraH)
		}
		pic := m.imgs.block(a.preview, a.w, a.h, min(48, w-8), m.attachRows())
		if pic == "" {
			pic = sText.Render(icons.photo + " " + a.name)
		}
		title := "Enviar foto"
		switch {
		case a.sticker:
			title = "Enviar como figurinha"
		case len(a.more) > 0:
			title = fmt.Sprintf("Enviar %d arquivos", len(a.more)+1)
		}
		head := "  " + sText.Render(icons.attach+"  "+title) + "   " + hint
		body := lipgloss.JoinHorizontal(lipgloss.Top, "    ", pic)
		return fitHeight(paint(head+"\n\n"+body, cDefault, w), cDefault, w, g.extraH)
	}
	r := m.replyTo
	name := r.SenderName
	switch {
	case r.FromMe:
		name = "Você"
	case m.activeChat.Kind == "channel":
		name = m.activeChat.Name
	}
	q := quoteBlock(&ipc.Quote{Sender: r.Sender, SenderName: name, Text: r.Text}, w-12, cDefault)
	closeHint := sText2.Render(icons.close + " esc")
	row := lipgloss.JoinHorizontal(lipgloss.Top, "    ", q, "  ", closeHint)
	return fitHeight(paint("\n"+row, cDefault, w), cDefault, w, g.extraH)
}

// recDest: para quem a gravação vai.
func recDest(to recTo) string {
	s := sText2.Render(" para ") + sText.Bold(true).Render(ansi.Truncate(oneLine(to.name), 24, "…"))
	if to.reply != nil {
		s += sText2.Render(" (resposta)")
	}
	return s
}

// viewInput desenha a caixa de escrita no estilo do Claude Code: borda
// arredondada, prompt "❯" e o fundo do terminal. A borda ganha a cor de
// acento quando há texto, resposta ou anexo em andamento.
func (m *model) viewInput(g geometry) string {
	fieldW := g.fieldW
	if reason := m.cantWrite(); reason != "" {
		// Grupo só de admins: a caixa explica em vez de aceitar texto.
		lines := make([]string, max(1, m.input.Height()))
		for i := range lines {
			lines[i] = strings.Repeat(" ", fieldW+2+g.btnsW)
		}
		t := ansi.Truncate(upperFirst(reason), fieldW+2+g.btnsW, "…")
		lines[0] = sText2.Italic(true).Render(t) + strings.Repeat(" ", max(0, fieldW+2+g.btnsW-ansi.StringWidth(t)))
		return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cDivider).Padding(0, 1).
			Render(strings.Join(lines, "\n"))
	}
	lines := strings.Split(m.input.View(), "\n")
	for i, l := range lines {
		prefix := "  "
		if i == 0 {
			prefix = sText2.Render("❯") + " "
			if m.input.Value() != "" {
				prefix = sGreen.Render("❯") + " "
			}
		}
		l = ansi.Truncate(l, fieldW, "")
		// Figurinha, clipe e microfone à direita, na última linha (clicáveis).
		buttons := strings.Repeat(" ", g.btnsW)
		if i == len(lines)-1 {
			st, cl := sText2, sText2
			if m.picking {
				st = sGreen
			}
			if m.attach != nil && !m.attach.image {
				cl = sGreen
			}
			buttons = "  " + st.Render(icons.sticker) + "  " + cl.Render(icons.attach) + "  "
			if m.rec != nil || m.recReview != nil {
				buttons += sGreen.Render(icons.send) // gravado: clicar envia
			} else {
				buttons += sText2.Render(icons.mic)
			}
		}
		lines[i] = prefix + l + strings.Repeat(" ", max(0, fieldW-ansi.StringWidth(l))) + buttons
	}
	border := cText2
	if m.input.Value() != "" || m.replyTo != nil || m.attach != nil {
		border = cGreen
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(border).
		Padding(0, 1).
		Render(strings.Join(lines, "\n"))
}

func (m *model) viewFooter() string {
	var help string
	switch {
	case m.stories != nil:
		help = m.statusFooter()
	case m.searching && m.pickingContact:
		help = "mandar contato: digite para filtrar · enter manda · esc cancela"
	case m.searching && m.forwarding != nil:
		help = m.forwardHelp()
	case m.searching && m.newGroup != nil:
		help = m.newGroupHelp()
	case m.selAnchor >= 0:
		help = fmt.Sprintf("%d selecionadas · shift+↑/↓ ajusta · alt+c copia · alt+w encaminha · alt+d apaga para mim · seta desfaz", len(m.selectedMsgs()))
	case m.searching:
		help = "digite para filtrar · ↑/↓ escolher · enter abrir · esc sair da busca"
	case m.attach != nil:
		help = "enter envia a imagem · esc cancela"
	case m.picking:
		help = "setas escolhem · enter ou clique envia · esc fecha"
	case m.rec != nil:
		help = "gravando pelo microfone · p pausa/continua · enter envia · espaço para e ouve · esc descarta"
	case m.recReview != nil:
		help = "espaço ouve/pausa · enter envia · esc descarta"
	case m.play != nil && m.play.id != "rec-review":
		help = m.miniPlayer()
	case m.reacting:
		help = "1–6 reage · 0 tira a sua reação · esc fecha"
	case m.focus == paneList:
		help = "↑/↓ chats · enter abrir · tab conversa · " + keyFor("search") + " pesquisar · alt+1..4 filtros · " + keyFor("archived") + " arquivadas · " + strings.ToUpper(keyFor("help")) + " ajuda"
	default:
		help = "↑/↓ mensagem · alt+. menu · " + keyFor("reply") + " responder · " + keyFor("react") + " reagir · " + keyFor("open") + " abrir · " + keyFor("copy") + " copiar · " + keyFor("edit") + " editar · " + keyFor("delete") + " apagar · " + keyFor("forward") + " encaminhar · " + strings.ToUpper(keyFor("help")) + " ajuda"
	}
	left := sText2.Render(help)
	call := m.callBar(time.Now())
	if call != "" {
		left = call
	}
	if m.note != "" && call == "" {
		left = fg(cDanger).Bold(true).Render("⚠ " + m.note)
	}
	if m.flash != "" && time.Since(m.flashAt) < 6*time.Second {
		left = fg(cDanger).Render(m.flash)
		if call != "" { // a barra da chamada não some atrás de um aviso
			left = call + "  " + left
		}
	}
	dot := fg(lipgloss.Color("#ffd279")).Render("●")
	switch m.status {
	case "online":
		dot = sGreen.Render("●")
	case "offline", "logged_out":
		dot = fg(cDanger).Render("●")
	}
	right := dot + " " + sText2.Render(m.status) + " "
	if badge := m.syncBadge(); badge != "" {
		right = badge + sText2.Render(" · ") + right
	}
	left = ansi.Truncate(" "+left, m.w-lipgloss.Width(right)-1, "…")
	gap := max(1, m.w-lipgloss.Width(left)-lipgloss.Width(right))
	return paint(left+strings.Repeat(" ", gap)+right, cBgList, m.w)
}

var syncFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (m *model) tickSync() tea.Cmd {
	if m.sync == nil || m.syncTicking {
		return nil
	}
	m.syncTicking = true
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return syncTickMsg{} })
}

func (m *model) syncBadge() string {
	if m.sync == nil {
		return ""
	}
	spin := sGreen.Render(syncFrames[m.syncFrame%len(syncFrames)])
	switch {
	case m.sync.Kind == "history" && m.sync.Percent > 0:
		return spin + " " + sText2.Render(fmt.Sprintf("sincronizando histórico %d%%", m.sync.Percent))
	case m.sync.Kind == "history":
		return spin + " " + sText2.Render("sincronizando histórico…")
	case m.sync.Total > 0:
		pct := m.sync.Percent
		if pct <= 0 {
			pct = min(100, m.sync.Done*100/m.sync.Total)
		}
		return spin + " " + sText2.Render(fmt.Sprintf("sincronizando %d%% (%d/%d)", pct, m.sync.Done, m.sync.Total))
	default:
		return spin + " " + sText2.Render("sincronizando…")
	}
}

func (m *model) viewStickers(w int) string {
	tabs := [2]string{"Favoritas", "Recentes das conversas"}
	for i, t := range tabs {
		if i == m.stickTab {
			tabs[i] = sGreen.Bold(true).Underline(true).Render(t)
		} else {
			tabs[i] = sText2.Render(t)
		}
	}
	head := "  " + sText.Render(icons.sticker) + "  " + tabs[0] + "  " + tabs[1] + "   " +
		sText2.Render("tab troca · setas escolhem · enter envia · esc fecha")
	switch {
	case m.stickLoad && len(m.stickers) == 0:
		return head + "\n\n  " + sText2.Render("carregando… (a primeira vez baixa as figurinhas)")
	case len(m.stickers) == 0 && m.stickTab == stickFav:
		return head + "\n\n  " + sText2.Render("nenhuma favorita ainda: favorite figurinhas no celular e elas aparecem aqui")
	case len(m.stickers) == 0:
		return head + "\n\n  " + sText2.Render("nenhuma figurinha ainda: as que chegarem nas conversas aparecem aqui")
	}
	per := m.stickPerRow()
	var rows []string
	for r := m.stickTop; r < m.stickTop+2; r++ {
		var cells []string
		for c := 0; c < per; c++ {
			i := r*per + c
			if i >= len(m.stickers) {
				break
			}
			st := m.stickers[i]
			pic := m.imgs.media(&ipc.Media{Preview: st.Preview, Width: st.Width, Height: st.Height,
				Frames: st.Frames, Delays: st.Delays}, stickCellW-2, stickCellH-2)
			if pic == "" {
				pic = sText2.Render(icons.sticker)
			}
			border := cText2
			if i == m.stickSel {
				border = cGreen
			}
			// Place centraliza num espaço fixo de 10×5; a borda vem por fora
			// (Width/Height do lipgloss v2 contam a borda e quebrariam a imagem).
			inner := lipgloss.Place(stickCellW-2, stickCellH-2, lipgloss.Center, lipgloss.Center, pic)
			cell := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).Render(inner)
			cells = append(cells, cell, " ")
		}
		if len(cells) > 0 {
			rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, append([]string{" "}, cells...)...))
		}
	}
	return head + "\n" + strings.Join(rows, "\n")
}

// stickerAt devolve a figurinha sob o clique (coordenadas da tela), ou -1.
func (m *model) stickerAt(g geometry, x, y int) int {
	if !m.picking || y < g.extraY+1 || x < g.chatX+1 {
		return -1
	}
	r := (y-g.extraY-1)/stickCellH + m.stickTop
	c := (x - g.chatX - 1) / (stickCellW + 1)
	per := m.stickPerRow()
	if c >= per {
		return -1
	}
	if i := r*per + c; i < len(m.stickers) {
		return i
	}
	return -1
}

// viewer é a foto aberta em tela cheia (ctrl+o numa foto já baixada).
type viewer struct {
	media   *ipc.Media
	caption string
}

// viewPhoto ocupa a tela inteira com a foto centralizada, a legenda e os
// atalhos.
func (m *model) viewPhoto() string {
	v := m.viewing
	pic := m.imgs.media(v.media, m.w-4, m.h-4)
	if pic == "" {
		pic = sText2.Render("não deu para desenhar a foto")
	}
	body := pic
	if v.caption != "" {
		body += "\n" + sText.Render(ansi.Truncate(oneLine(v.caption), m.w-4, "…"))
	}
	screen := lipgloss.Place(m.w, m.h-1, lipgloss.Center, lipgloss.Center, body)
	help := sText2.Render(" esc fecha · o abre no programa externo")
	return screen + "\n" + help
}

// listWidth: 40 colunas no mínimo, para os filtros caberem com os nomes
// completos ("Tudo  Não lidas 14  Grupos 7  Canais").
func listWidth(w int) int {
	if n := cfg.Interface.ListWidth; n > 0 {
		return max(30, min(n, w/2)) // [interface] list_width
	}
	return max(40, min(52, w*32/100))
}

func lastSeenText(ms int64) string {
	t := time.UnixMilli(ms)
	now := time.Now()
	switch {
	case sameDay(t, now):
		return "hoje às " + t.Format("15:04")
	case sameDay(t, now.AddDate(0, 0, -1)):
		return "ontem às " + t.Format("15:04")
	}
	return "em " + t.Format("02/01 às 15:04")
}

// viewHelp: todos os atalhos numa tela só (F1 ou alt+h; qualquer tecla fecha).
func (m *model) viewHelp() string {
	sections := []struct {
		title string
		keys  [][2]string
	}{
		{"Navegar", [][2]string{
			{"↑ ↓", "chats na lista, ou mensagens na conversa"}, {"tab", "troca entre lista e conversa"},
			{"pgup pgdn", "rolar a conversa"}, {keyFor("search"), "pesquisar conversa, contato da agenda ou texto"},
			{"ctrl+f", "procurar nesta conversa (enter/↑ mais antigo, ↓ mais novo)"},
			{"tipo: data:", "filtros da busca: tipo:pdf, tipo:foto, data:12/10, antes:/depois:, data:hoje"},
			{keyFor("status"), "seção Status (ou clique no título): ↑/↓ pessoa, ←/→ status, r responde, n texto, f foto/vídeo"},
			{"v  alt+d", "no seu status: quem viu / apagar para todos"},
			{"alt+g", "central de mídia: fotos, vídeos, docs, links e áudios de todas as conversas"},
			{"alt+↑ alt+↓", "conversa de cima / de baixo"}, {"alt+n", "próxima conversa com não lidas"},
			{"alt+1…6", "filtros (Tudo, Não lidas, Grupos, Canais, ★ favoritas, ☰ listas do celular)"}, {keyFor("archived"), "arquivadas"},
			{"esc", "cancela o que estiver aberto"}, {"ctrl+c", "limpa o campo; vazio, duas vezes, sai"},
		}},
		{"Escrever", [][2]string{
			{"enter", "envia"}, {"shift+enter", "nova linha"}, {keyFor("paste"), "cola print (ou texto)"},
			{keyFor("attach"), "anexar (ou / no campo): foto, arquivo, figurinha, enquete, evento, contato"}, {keyFor("stickers"), "figurinhas (tab: favoritas/recentes)"},
			{keyFor("record"), "gravar mensagem de voz, ou clique no microfone (espaço para e ouve antes de enviar)"},
			{"alt+v", "velocidade do áudio (1×, 1,5×, 2×)"}, {"←/→", "áudio tocando, campo vazio: volta/avança 5 s"},
			{"alt+x", "para o áudio"},
			{keyFor("call_start"), "ligar para a pessoa (ou o botão no cabeçalho; duas vezes confirma) ([calls] no config)"},
			{keyFor("call_answer") + " " + keyFor("call_hangup") + " " + keyFor("call_mute"), "chamada: atender, recusar ou desligar, mudo"},
		}},
		{"Chat", [][2]string{
			{keyFor("profile"), "perfil do contato ou grupo: foto, recado, participantes, mídia (ou clique no cabeçalho)"},
			{keyFor("me"), "Eu: sua foto (trocar, tirar), nome, recado, privacidade, novo grupo/canal e desconectar (ou clique na sua foto no topo)"},
			{"alt+e no perfil", "administrar o grupo: nome, descrição, foto, adicionar, permissões, pedidos"},
			{keyFor("chat_menu"), "menu do chat: fixar, arquivar, silenciar, marcar como lida (ou botão direito na lista)"},
		}},
		{"Mensagem selecionada", [][2]string{
			{keyFor("reply"), "responder (ou botão direito)"}, {keyFor("react"), "reagir (1–6, ou digite o nome de qualquer emoji)"},
			{keyFor("open"), "abrir foto, vídeo, documento, link, ou tocar áudio"},
			{keyFor("copy"), "copiar texto"}, {keyFor("edit"), "editar (sua, até 15 min)"}, {"ctrl+↑", "editar a sua última mensagem"},
			{":nome", "emoji pelo nome (:kkk → 😂, :cora → ❤️)"},
			{keyFor("delete"), "apagar: para mim ou para todos (alt+z desfaz o para mim)"},
			{"alt+. ou botão direito", "menu da mensagem (responder em privado, abrir, copiar…)"},
			{"alt+s", "favoritar a mensagem (★); alt+5 lista as favoritas"},
			{"alt+p", "ir para a mensagem fixada (fixar: menu da mensagem)"}, {keyFor("forward"), "encaminhar (enter marca até 5 conversas, alt+w envia)"},
			{"enter", "com o campo vazio, numa mensagem não enviada: tenta de novo"},
			{"alt+j  alt+k", "mensagem não enviada: volta para o campo / descarta"},
			{"shift+↑ shift+↓", "selecionar várias (alt+c copia, alt+w encaminha, alt+d apaga)"},
		}},
	}
	var b strings.Builder
	b.WriteString(sBold.Render("zapterm · atalhos") + "\n")
	for _, sec := range sections {
		b.WriteString("\n" + sGreen.Bold(true).Render(sec.title) + "\n")
		for _, k := range sec.keys {
			b.WriteString("  " + sText.Bold(true).Render(fmt.Sprintf("%-12s", k[0])) + "  " + sText2.Render(k[1]) + "\n")
		}
	}
	b.WriteString("\n" + sText2.Render("mouse: clique abre e seleciona · botão direito responde · shift+clique abre link") + "\n")
	b.WriteString(sText2.Render("qualquer tecla fecha"))
	return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, b.String())
}

// ephemeralLabel: prazo das mensagens temporárias por extenso.
func ephemeralLabel(secs int) string {
	switch {
	case secs%86400 == 0 && secs >= 86400:
		if d := secs / 86400; d == 1 {
			return "24 horas"
		} else {
			return fmt.Sprintf("%d dias", d)
		}
	case secs%3600 == 0 && secs >= 3600:
		return fmt.Sprintf("%d h", secs/3600)
	}
	return fmt.Sprintf("%d min", max(1, secs/60))
}

// miniPlayer: o áudio tocando, na barra de baixo (aparece também fora da
// conversa dele) com os atalhos do player.
func (m *model) miniPlayer() string {
	p := m.play
	_, e := m.playState()
	icon := icons.pause
	if p.paused {
		icon = icons.play
	}
	who := p.name
	if p.chat != m.active {
		for _, c := range m.chats {
			if c.JID == p.chat && c.Name != who {
				who += " em " + c.Name
			}
		}
	}
	s := icon + " " + who + " " + fmtDur(e)
	if p.total > 0 {
		s += "/" + fmtDur(p.total)
	}
	if p.ctl != nil {
		s += " · " + speedLabel(m.audioSpeed) + " · alt+v velocidade · ←/→ 5 s"
	}
	return s + " · alt+x para"
}
