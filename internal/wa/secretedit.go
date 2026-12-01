package wa

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Edições cifradas com o segredo da mensagem original (texto, evento, enquete
// e opção nova de enquete). Decifrar não prova quem escreveu, porque o grupo
// todo conhece o segredo: a autorização é a mesma das outras (mayChange).

// secretEdits: os tipos que mudam outra mensagem. Os demais ficam de fora.
var secretEdits = map[waE2E.SecretEncryptedMessage_SecretEncType]bool{
	waE2E.SecretEncryptedMessage_EVENT_EDIT:      true,
	waE2E.SecretEncryptedMessage_MESSAGE_EDIT:    true,
	waE2E.SecretEncryptedMessage_POLL_EDIT:       true,
	waE2E.SecretEncryptedMessage_POLL_ADD_OPTION: true,
	// Não mudam mensagem nenhuma daqui.
	waE2E.SecretEncryptedMessage_UNKNOWN:          false,
	waE2E.SecretEncryptedMessage_MESSAGE_SCHEDULE: false,
}

const (
	pollMaxOptions = 12  // o mesmo limite de criar (sendPoll)
	pollMaxName    = 255 // caracteres do nome de uma opção
)

func isAddOption(m *waE2E.Message) bool {
	return m.GetSecretEncryptedMessage() != nil &&
		m.GetSecretEncryptedMessage().GetSecretEncType() == waE2E.SecretEncryptedMessage_POLL_ADD_OPTION
}

// pollOpen: a enquete guardada aceita opções novas e, em ts, não tinha acabado.
func pollOpen(raw []byte, ts time.Time) bool {
	var pm waE2E.Message
	if len(raw) == 0 || proto.Unmarshal(raw, &pm) != nil {
		return false
	}
	p := pollOf(&pm)
	if p == nil || !p.GetAllowAddOption() {
		return false
	}
	end := p.GetEndTime()
	if end <= 0 {
		return true
	}
	if end < 1e12 { // em segundos
		end *= 1000
	}
	return changeTS(ts) < end
}

// applySecret decifra e aplica a edição, já autorizada.
func (d *Daemon) applySecret(ctx context.Context, e *events.Message, m ipc.Message, raw []byte, live bool) {
	dec := d.decSecretFn
	if dec == nil {
		dec = d.cli.DecryptSecretEncryptedMessage
	}
	plain, err := dec(ctx, e)
	if err != nil {
		d.log.Debug("edição cifrada", "id", m.ID, "err", err)
		return
	}
	content, err := secretContent(plain, m.ID)
	if err != nil {
		d.log.Debug("edição cifrada", "id", m.ID, "err", err)
		return
	}
	var old waE2E.Message
	if len(raw) > 0 && proto.Unmarshal(raw, &old) != nil {
		return
	}
	if isAddOption(e.Message) {
		d.addPollOption(m, &old, content, live)
		return
	}
	if !sameContent(e.Message.GetSecretEncryptedMessage().GetSecretEncType(), m, &old, content, len(raw) > 0) {
		d.log.Debug("edição cifrada: o conteúdo é de outro tipo", "id", m.ID)
		return
	}
	d.applyEdit(m, raw, content, e.Info.Timestamp, live)
}

var errOtherTarget = errors.New("a edição aponta para outra mensagem")

// secretContent tira o conteúdo do que foi decifrado: vem direto, ou como uma
// edição comum. Se disser qual é o alvo, tem de ser o mesmo de fora.
func secretContent(plain *waE2E.Message, target string) (*waE2E.Message, error) {
	content := unwrapContent(plain)
	if content == nil {
		return nil, errors.New("vazia")
	}
	points := func(k *waCommon.MessageKey) bool { return k == nil || k.GetID() == target }
	if pm := content.GetProtocolMessage(); pm != nil {
		if pm.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT {
			return nil, errors.New("não é uma edição")
		}
		if !points(pm.GetKey()) {
			return nil, errOtherTarget
		}
		if content = unwrapContent(pm.GetEditedMessage()); content == nil {
			return nil, errors.New("vazia")
		}
	}
	if a := content.GetPollAddOptionMessage(); a != nil && !points(a.GetPollCreationMessageKey()) {
		return nil, errOtherTarget
	}
	return content, nil
}

// sameContent: o conteúdo novo é do tipo do alvo (enquete continua enquete).
func sameContent(typ waE2E.SecretEncryptedMessage_SecretEncType, m ipc.Message, old, now *waE2E.Message, hasRaw bool) bool {
	if !hasRaw {
		// Do histórico antigo só se sabe o tipo geral.
		kind, _ := describe(now)
		return typ == waE2E.SecretEncryptedMessage_MESSAGE_EDIT && kind == m.Kind && kind != "other"
	}
	a, b := contentType(old), contentType(now)
	switch typ {
	case waE2E.SecretEncryptedMessage_EVENT_EDIT:
		return a == "event" && b == "event"
	case waE2E.SecretEncryptedMessage_POLL_EDIT:
		return a == "poll" && b == "poll"
	}
	return a != "" && a == b
}

// contentType: o campo do conteúdo, juntando as formas do mesmo tipo.
func contentType(m *waE2E.Message) string {
	switch {
	case m.Conversation != nil || m.GetExtendedTextMessage() != nil:
		return "text"
	case m.GetEventMessage() != nil:
		return "event"
	case pollOf(m) != nil:
		return "poll"
	}
	name := ""
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		n := string(fd.Name())
		if n == "messageContextInfo" || strings.HasSuffix(n, "enderKeyDistributionMessage") {
			return true
		}
		name = n
		return false
	})
	return name
}

// addPollOption põe a opção nova na enquete. Só acrescenta: quem não é o autor
// não muda mais nada nela, e os votos ficam.
func (d *Daemon) addPollOption(m ipc.Message, old, content *waE2E.Message, live bool) {
	p := pollOf(old)
	if p == nil {
		return
	}
	var add []*waE2E.PollCreationMessage_Option
	if o := content.GetPollAddOptionMessage().GetAddOption(); o != nil {
		add = append(add, o)
	}
	for _, o := range pollOf(content).GetOptions() {
		add = append(add, o)
	}
	has := map[string]bool{}
	for _, o := range p.GetOptions() {
		has[strings.TrimSpace(o.GetOptionName())] = true
	}
	changed := false
	for _, o := range add {
		name := strings.TrimSpace(o.GetOptionName())
		if name == "" || has[name] || utf8.RuneCountInString(name) > pollMaxName || len(p.Options) >= pollMaxOptions {
			continue
		}
		has[name] = true
		// O nome como veio: o voto é o hash dele.
		p.Options = append(p.Options, &waE2E.PollCreationMessage_Option{OptionName: proto.String(o.GetOptionName())})
		changed = true
	}
	if !changed {
		return
	}
	raw, err := proto.Marshal(old)
	if err != nil {
		return
	}
	ok, err := d.st.SetRaw(m.Chat, m.ID, raw)
	if err != nil {
		d.log.Error("opção de enquete", "err", err)
	}
	if ok && live {
		d.pushChanged(m.Chat, m.ID)
	}
}
