package tui

import (
	"encoding/json"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// O daemon diz quais chamadas estão vivas: a TUI pede a lista ao conectar
// (OpCalls) e depois acompanha cada mudança (EvCall). Quem decide que um toque
// acabou, inclusive pelo limite de tempo, é o daemon.

type callsMsg struct {
	cli   *ipc.Client
	calls []ipc.Call
}

// loadCalls pede as chamadas vivas. Sem resposta (daemon que não conhece
// "calls", ou sem sessão), não há erro na tela: ficam só os eventos.
func (m *model) loadCalls() tea.Cmd {
	m.forgetCalls()
	cli := m.cli
	return func() tea.Msg {
		var out []ipc.Call
		if err := cli.Call(ipc.Request{Op: ipc.OpCalls}, &out); err != nil {
			return nil
		}
		return callsMsg{cli, out}
	}
}

func (m *model) forgetCalls() {
	m.liveCalls, m.endedCalls = map[string]ipc.Call{}, map[string]bool{}
}

// onCalls junta a resposta com os eventos que chegaram enquanto ela vinha;
// eles valem mais que ela.
func (m *model) onCalls(msg callsMsg) {
	if msg.cli != m.cli {
		return
	}
	for _, c := range msg.calls {
		if _, ok := m.liveCalls[c.Msg]; !ok && !m.endedCalls[c.Msg] {
			m.setCall(c)
		}
	}
	m.rerenderKeepingPlace()
}

func (m *model) onCallEvent(data json.RawMessage) {
	var c ipc.Call
	if json.Unmarshal(data, &c) != nil || c.Msg == "" {
		return
	}
	m.setCall(c)
	if c.Chat == m.active {
		m.rerenderKeepingPlace()
	}
}

func (m *model) setCall(c ipc.Call) {
	if m.liveCalls == nil {
		m.forgetCalls()
	}
	if c.State == ipc.CallEnded {
		delete(m.liveCalls, c.Msg)
		m.endedCalls[c.Msg] = true
		return
	}
	delete(m.endedCalls, c.Msg)
	m.liveCalls[c.Msg] = c
}

// isRingingCall: a linha é de uma chamada que está tocando agora.
func isRingingCall(m ipc.Message, calls map[string]ipc.Call) bool {
	c, ok := calls[m.ID]
	return ok && c.Chat == m.Chat && c.State == ipc.CallRinging
}
