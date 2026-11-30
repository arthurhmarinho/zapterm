package tui

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// Rascunhos entre execuções: só o texto de cada conversa, num arquivo 0600 em
// ~/.local/share/zapterm, um por conta. Cada TUI grava só o que ela mudou,
// por cima do que houver, para duas abertas não apagarem uma a da outra.

var draftSaveDelay = 2 * time.Second // os testes encurtam

type draftSaveMsg struct{}

// draftUser é a conta dos rascunhos ("" = sem conta, ou desconectando).
func (m *model) draftUser() string {
	user, _, _ := strings.Cut(m.me, "@")
	return user
}

func readDrafts(user string) map[string]string {
	out := map[string]string{}
	f, err := paths.Drafts(user)
	if err != nil {
		return out
	}
	if b, err := os.ReadFile(f); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	if out == nil { // arquivo com "null"
		out = map[string]string{}
	}
	return out
}

// loadDrafts traz os rascunhos da conta, uma vez por conta. O que já está
// sendo escrito nesta TUI ganha do arquivo.
func (m *model) loadDrafts() {
	user := m.draftUser()
	if user == "" || m.draftsOf == user {
		return
	}
	m.draftsOf = user
	m.draftSaved = readDrafts(user)
	if m.drafts == nil {
		m.drafts = map[string]draft{}
	}
	for jid, text := range m.draftSaved {
		if _, ok := m.drafts[jid]; ok || jid == m.active || jid == statusChat {
			continue
		}
		m.drafts[jid] = draft{text: text}
	}
	if t := m.draftSaved[m.active]; t != "" && m.active != "" && m.input.Value() == "" && m.editing == nil {
		m.input.SetValue(t)
		m.layout()
	}
}

// currentDrafts é o texto de todas as conversas, inclusive a aberta.
func (m *model) currentDrafts() map[string]string {
	out := map[string]string{}
	for jid, d := range m.drafts {
		if t := d.text; strings.TrimSpace(t) != "" {
			out[jid] = t
		}
	}
	if m.active != "" {
		switch {
		case m.editing != nil:
			// Editando: a caixa tem a mensagem, não o rascunho.
		case strings.TrimSpace(m.input.Value()) != "":
			out[m.active] = m.input.Value()
		default:
			delete(out, m.active)
		}
	}
	return out
}

// persistDrafts grava o que mudou desde a última gravação.
func (m *model) persistDrafts() {
	user := m.draftUser()
	if user == "" || m.draftsOf != user {
		return
	}
	now := m.currentDrafts()
	file := readDrafts(user)
	changed := false
	for jid, text := range now {
		if m.draftSaved[jid] != text {
			file[jid], changed = text, true
		}
	}
	for jid := range m.draftSaved {
		if _, ok := now[jid]; !ok {
			delete(file, jid)
			changed = true
		}
	}
	m.draftSaved = now
	if !changed {
		return
	}
	f, err := paths.Drafts(user)
	if err != nil {
		return
	}
	if len(file) == 0 {
		_ = os.Remove(f)
		return
	}
	if b, err := json.Marshal(file); err == nil {
		if err := paths.WriteAtomic(f, b); err != nil {
			m.setFlash("rascunhos: " + err.Error())
		}
	}
}

// forgetDrafts: a conta desconectou; nada do que foi escrito fica.
func (m *model) forgetDrafts() {
	if user := m.draftUser(); user != "" {
		if f, err := paths.Drafts(user); err == nil {
			_ = os.Remove(f)
		}
	}
	m.drafts, m.draftSaved, m.draftsOf = nil, nil, ""
	m.input.Reset()
	m.replyTo, m.attach, m.editing = nil, nil, nil
}

// scheduleDrafts grava daqui a pouco, se algo mudou.
func (m *model) scheduleDrafts() tea.Cmd {
	if m.draftTick || m.draftsOf == "" || !m.draftsChanged() {
		return nil
	}
	m.draftTick = true
	return tea.Tick(draftSaveDelay, func(time.Time) tea.Msg { return draftSaveMsg{} })
}

func (m *model) draftsChanged() bool {
	now := m.currentDrafts()
	if len(now) != len(m.draftSaved) {
		return true
	}
	for jid, t := range now {
		if m.draftSaved[jid] != t {
			return true
		}
	}
	return false
}
