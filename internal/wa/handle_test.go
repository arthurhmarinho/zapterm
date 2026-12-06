package wa

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// O que cada operação manda pelo WhatsApp e o que grava; se o envio falha, nada
// muda aqui.
func TestOperacoesQueEnviam(t *testing.T) {
	g := grupoJID.String()
	casos := []struct {
		nome   string
		req    ipc.Request
		mandou func(*waE2E.Message) bool
		gravou func(*Daemon) bool
	}{
		{"apagar a sua", ipc.Request{Op: ipc.OpRevoke, Chat: g, Msg: "minha"},
			func(m *waE2E.Message) bool { return m.GetProtocolMessage().GetKey().GetID() == "minha" },
			func(d *Daemon) bool { m, _, _ := d.st.Message(g, "minha"); return m.Kind == "revoked" }},
		{"editar", ipc.Request{Op: ipc.OpEdit, Chat: g, Msg: "minha", Text: " novo "},
			func(m *waE2E.Message) bool {
				return m.GetEditedMessage().GetMessage().GetProtocolMessage().GetEditedMessage().GetConversation() == "novo"
			},
			func(d *Daemon) bool { m, _, _ := d.st.Message(g, "minha"); return m.Text == "novo" && m.Edited }},
		{"reagir", ipc.Request{Op: ipc.OpReact, Chat: g, Msg: "dela", Text: "👍"},
			func(m *waE2E.Message) bool {
				k := m.GetReactionMessage().GetKey()
				return m.GetReactionMessage().GetText() == "👍" && k.GetID() == "dela" && k.GetParticipant() == ana.String()
			},
			func(d *Daemon) bool {
				rs, _ := d.st.Reactions(g, []string{"dela"}, d.me())
				return len(rs["dela"]) == 1
			}},
		{"fixar", ipc.Request{Op: ipc.OpPin, Chat: g, Msg: "dela", Seconds: 86400},
			func(m *waE2E.Message) bool {
				p := m.GetPinInChatMessage()
				return p.GetType() == waE2E.PinInChatMessage_PIN_FOR_ALL && p.GetKey().GetParticipant() == ana.String() &&
					m.GetMessageContextInfo().GetMessageAddOnDurationInSecs() == 86400
			},
			func(d *Daemon) bool { p, _ := d.st.Pins(g); return len(p) == 1 }},
		{"salvar temporária", ipc.Request{Op: ipc.OpKeep, Chat: g, Msg: "dela", Text: "1"},
			func(m *waE2E.Message) bool {
				return m.GetKeepInChatMessage().GetKeepType() == waE2E.KeepType_KEEP_FOR_ALL
			},
			func(d *Daemon) bool { m, _, _ := d.st.Message(g, "dela"); return m.Kept }},
		{"encaminhar", ipc.Request{Op: ipc.OpForward, Chat: anaJID, SrcChat: g, Msg: "dela"},
			func(m *waE2E.Message) bool { return m.GetExtendedTextMessage().GetContextInfo().GetIsForwarded() },
			func(d *Daemon) bool { m, _, _ := d.st.Message(anaJID, "saiu"); return m.Text == "olá" }},
		{"responder", ipc.Request{Op: ipc.OpSend, Chat: g, Text: "sim ", ReplyTo: "dela", Mentions: []string{ana.String()}},
			func(m *waE2E.Message) bool {
				ci := m.GetExtendedTextMessage().GetContextInfo()
				return ci.GetStanzaID() == "dela" && ci.GetParticipant() == ana.String() && len(ci.GetMentionedJID()) == 1 &&
					ci.GetExpiration() == 86400
			},
			func(d *Daemon) bool {
				m, _, _ := d.st.Message(g, "saiu")
				return m.Text == "sim" && m.Quote != nil && m.Expires > 0
			}},
		{"contato", ipc.Request{Op: ipc.OpSendContact, Chat: g, Msg: bia.String(), Text: "~Bia"},
			func(m *waE2E.Message) bool { return m.GetContactMessage().GetDisplayName() == "Bia" },
			func(d *Daemon) bool { m, _, _ := d.st.Message(g, "saiu"); return m.Text == "[contato: Bia]" }},
		{"enquete", ipc.Request{Op: ipc.OpSendPoll, Chat: g, Text: "?", Options: []string{"a", "a", " b "}, Seconds: 1},
			func(m *waE2E.Message) bool {
				return len(pollOf(m).GetOptions()) == 2 && pollOf(m).GetSelectableOptionsCount() == 1
			},
			func(d *Daemon) bool { _, raw, _ := d.st.Message(g, "saiu"); return len(raw) > 0 }},
		{"evento", ipc.Request{Op: ipc.OpSendEvent, Chat: g, Text: "Festa", Before: 1900000000000, Options: []string{"traga gelo", "casa"}},
			func(m *waE2E.Message) bool {
				e := m.GetEventMessage()
				return e.GetStartTime() == 1900000000 && e.GetDescription() == "traga gelo" && e.GetLocation().GetName() == "casa" &&
					len(m.GetMessageContextInfo().GetMessageSecret()) == 32
			},
			func(d *Daemon) bool { m, _, _ := d.st.Message(g, "saiu"); return m.Kind == "other" }},
	}
	for _, c := range casos {
		for _, falha := range []bool{false, true} {
			// Subteste: cada daemon fecha antes do próximo (descritores abertos). O nome
			// entra no caminho do banco e do socket: sem "#" (começa o fragmento da URI do
			// SQLite e todos os bancos viram um só) e curto (limite do caminho do socket).
			t.Run(fmt.Sprintf("%s_%v", c.nome, falha), func(t *testing.T) {
				d, _ := daemonComGrupo(t)
				_, _ = d.st.SetEphemeral(g, 86400)
				agora := time.Now()
				d.onMessage(context.Background(), evento("minha", de(grupoJID, euJID), agora, textoE2E("oi")), false)
				d.onMessage(context.Background(), evento("dela", de(grupoJID, ana), agora, textoE2E("olá")), false)
				var saiu []*waE2E.Message
				d.sendFn = func(_ context.Context, _ types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error) {
					saiu = append(saiu, proto.Clone(m).(*waE2E.Message))
					if falha {
						return whatsmeow.SendResponse{}, errors.New("recusado")
					}
					return whatsmeow.SendResponse{ID: "saiu", Timestamp: agora}, nil
				}
				_, err := d.handle(1, c.req)
				if (err != nil) != falha {
					t.Errorf("%s (falha %v): %v", c.nome, falha, err)
					return
				}
				if len(saiu) != 1 || !c.mandou(saiu[0]) {
					t.Errorf("%s: mandou %v", c.nome, saiu)
				}
				if c.gravou(d) == falha {
					t.Errorf("%s (falha %v): gravou %v", c.nome, falha, !falha)
				}
			})
		}
	}
}

// O que nem chega a sair.
func TestOperacoesRecusadas(t *testing.T) {
	g := grupoJID.String()
	d, saiu := daemonComGrupo2(t)
	d.onMessage(context.Background(), evento("dela", de(grupoJID, ana), time.Now(), textoE2E("olá")), false)
	d.onMessage(context.Background(), evento("velha", de(grupoJID, euJID), time.Now().Add(-100*time.Hour), textoE2E("x")), false)
	admins(d)
	limparGrupo(t, d)
	for nome, r := range map[string]ipc.Request{
		"texto vazio":        {Op: ipc.OpSend, Chat: g, Text: " \n"},
		"resposta a nada":    {Op: ipc.OpSend, Chat: g, Text: "x", ReplyTo: "nao"},
		"editar a do outro":  {Op: ipc.OpEdit, Chat: g, Msg: "dela", Text: "x"},
		"editar velha":       {Op: ipc.OpEdit, Chat: g, Msg: "velha", Text: "x"},
		"editar para vazio":  {Op: ipc.OpEdit, Chat: g, Msg: "velha", Text: " "},
		"apagar velha":       {Op: ipc.OpRevoke, Chat: g, Msg: "velha"},
		"apagar sem admin":   {Op: ipc.OpRevoke, Chat: g, Msg: "dela"},
		"enquete sem opções": {Op: ipc.OpSendPoll, Chat: g, Text: "?", Options: []string{"a", "a"}},
		"evento sem data":    {Op: ipc.OpSendEvent, Chat: g, Text: "x"},
		"contato inválido":   {Op: ipc.OpSendContact, Chat: g, Msg: g},
		"arquivo que sumiu":  {Op: ipc.OpSendFile, Chat: g, Path: "/nao/existe"},
		"álbum de um só":     {Op: ipc.OpSendAlbum, Chat: g, Paths: []string{"/a.png"}},
		"reagir a nada":      {Op: ipc.OpReact, Chat: g, Msg: "nao", Text: "👍"},
		"operação estranha":  {Op: "voar"},
	} {
		if _, err := d.handle(1, r); err == nil {
			t.Errorf("%s passou", nome)
		}
	}
	if len(*saiu) != 0 {
		t.Fatalf("saiu %v", *saiu)
	}
}

func daemonComGrupo2(t *testing.T) (*Daemon, *[]envio) {
	t.Helper()
	d, _ := daemonComGrupo(t)
	var out []envio
	d.sendFn = func(_ context.Context, j types.JID, m *waE2E.Message) (whatsmeow.SendResponse, error) {
		out = append(out, envio{j, m})
		return whatsmeow.SendResponse{ID: "saiu", Timestamp: time.Now()}, nil
	}
	return d, &out
}
