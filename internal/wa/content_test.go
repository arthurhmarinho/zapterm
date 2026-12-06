package wa

import (
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Todo campo de waE2E.Message está classificado, e describe faz o que a
// classificação diz. Campo novo do WhatsApp falha aqui.
func TestTodoTipoDeMensagemTemDestino(t *testing.T) {
	fields := (&waE2E.Message{}).ProtoReflect().Descriptor().Fields()
	seen := map[string]bool{}
	for i := range fields.Len() {
		fd := fields.Get(i)
		name := string(fd.Name())
		seen[name] = true
		class, ok := msgFields[name]
		if !ok {
			t.Errorf("%s: tipo novo sem classificação em msgFields", name)
			continue
		}
		m := &waE2E.Message{}
		r := m.ProtoReflect()
		if fd.Kind() == protoreflect.StringKind {
			r.Set(fd, protoreflect.ValueOfString("oi"))
		} else {
			sub := r.Mutable(fd).Message()
			// Envelope: põe algo dentro.
			if in := sub.Descriptor().Fields().ByName("message"); in != nil && in.Kind() == protoreflect.MessageKind {
				sub.Set(in, protoreflect.ValueOfMessage((&waE2E.Message{Conversation: proto.String("dentro")}).ProtoReflect()))
			}
		}
		kind, text := describe(m)
		switch {
		case class == fieldUnwrap:
			if kind != "text" || text != "dentro" {
				t.Errorf("%s: não desembrulhou: %q %q", name, kind, text)
			}
		case class == fieldShow && strings.HasPrefix(name, "pollCreationMessageV4"):
			in := &waE2E.Message{PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{
				PollCreationMessageV3: &waE2E.PollCreationMessage{Name: proto.String("Carona?")}}}}
			if kind, text := describe(in); kind != "other" || text != "[enquete: Carona?]" {
				t.Errorf("%s: %q %q", name, kind, text)
			}
		case class == fieldShow:
			if kind == "" {
				t.Errorf("%s: a mensagem some", name)
			}
		case class == fieldMark:
			if kind != "other" || !strings.HasPrefix(text, "[") || !strings.HasSuffix(text, "]") {
				t.Errorf("%s: marcador %q %q", name, kind, text)
			}
		case strings.HasPrefix(class, "silencioso: ") && len(class) > len("silencioso: ")+3:
			if kind != "" {
				t.Errorf("%s: devia ser silencioso: %q %q", name, kind, text)
			}
		default:
			t.Errorf("%s: classe inválida %q (silencioso pede motivo)", name, class)
		}
	}
	for name := range msgFields {
		if !seen[name] {
			t.Errorf("%s: classificado mas não existe", name)
		}
	}
}

func TestTextoDasMensagensDeEmpresa(t *testing.T) {
	msg := func(m *waE2E.Message) string { k, s := describe(m); return k + "|" + s }
	casos := map[string]*waE2E.Message{
		"text|Promoção\nCompre já\nLoja\n▸ Ver https://x.y | Sair": {InteractiveMessage: &waE2E.InteractiveMessage{
			Header: &waE2E.InteractiveMessage_Header{Title: proto.String("Promoção")},
			Body:   &waE2E.InteractiveMessage_Body{Text: proto.String("Compre já")},
			Footer: &waE2E.InteractiveMessage_Footer{Text: proto.String("Loja")},
			InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{
				Buttons: []*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
					{ButtonParamsJSON: proto.String(`{"display_text":"Ver","url":"https://x.y"}`)},
					{ButtonParamsJSON: proto.String(`{"display_text":"Sair"}`)}, {ButtonParamsJSON: proto.String("lixo")}}}},
		}},
		"text|Seu código é 123\n▸ Copiar": {TemplateMessage: &waE2E.TemplateMessage{HydratedTemplate: &waE2E.TemplateMessage_HydratedFourRowTemplate{
			HydratedContentText: proto.String("Seu código é 123"),
			HydratedButtons: []*waE2E.HydratedTemplateButton{{HydratedButton: &waE2E.HydratedTemplateButton_QuickReplyButton{
				QuickReplyButton: &waE2E.HydratedTemplateButton_HydratedQuickReplyButton{DisplayText: proto.String("Copiar")}}}}}}},
		"text|Menu\nescolha\n▸ Pizza | Suco": {ListMessage: &waE2E.ListMessage{Title: proto.String("Menu"), Description: proto.String("escolha"),
			Sections: []*waE2E.ListMessage_Section{{Rows: []*waE2E.ListMessage_Row{{Title: proto.String("Pizza")}, {Title: proto.String("Suco")}}}}}},
		"text|Pizza": {ListResponseMessage: &waE2E.ListResponseMessage{Title: proto.String("Pizza")}},
		"text|Sim": {ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{
			SelectedDisplayText: "Sim"}}},
		"other|[produto: Bolo · R$ 12,50]": {ProductMessage: &waE2E.ProductMessage{Product: &waE2E.ProductMessage_ProductSnapshot{
			Title: proto.String("Bolo"), PriceAmount1000: proto.Int64(12500), CurrencyCode: proto.String("BRL")}}},
		"other|[pedido: 2 itens · R$ 30,00]\nsem cebola": {OrderMessage: &waE2E.OrderMessage{ItemCount: proto.Int32(2),
			TotalAmount1000: proto.Int64(30000), TotalCurrencyCode: proto.String("BRL"), Message: proto.String("sem cebola")}},
		"other|[pedido de pagamento: R$ 10,00 · almoço]": {RequestPaymentMessage: &waE2E.RequestPaymentMessage{
			Amount1000: proto.Uint64(10000), CurrencyCodeIso4217: proto.String("BRL"),
			NoteMessage: &waE2E.Message{Conversation: proto.String("almoço")}}},
		"text|recado": {GroupStatusMessageV2: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("recado")}}}},
	}
	for want, m := range casos {
		if got := msg(m); got != want {
			t.Errorf("%q\nquer %q", got, want)
		}
	}
	// A filha que repete a foto em HD não aparece; a de álbum, sim.
	filha := func(tp waE2E.MessageAssociation_AssociationType) *waE2E.Message {
		return &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			ImageMessage:       &waE2E.ImageMessage{},
			MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{AssociationType: tp.Enum()}}}}}
	}
	if got := msg(filha(waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD)); got != "|" {
		t.Errorf("HD repetida: %q", got)
	}
	if got := msg(filha(waE2E.MessageAssociation_MEDIA_ALBUM)); got != "image|[imagem]" {
		t.Errorf("item de álbum: %q", got)
	}
	// Citação de um tipo sem desenho próprio também aparece.
	q := quoteOf(&waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{Title: proto.String("Pizza"),
		ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("x"), QuotedMessage: &waE2E.Message{Conversation: proto.String("Menu")}}}})
	if q == nil || q.ID != "x" || q.Text != "Menu" {
		t.Errorf("citação: %+v", q)
	}
}

func TestConviteDeGrupoViraCartao(t *testing.T) {
	g := &waE2E.GroupInviteMessage{GroupName: proto.String("Trilha"), InviteCode: proto.String("abc"),
		Caption: proto.String("vem!"), InviteExpiration: proto.Int64(time.Now().Add(time.Hour).Unix())}
	c := inviteCard(&ipc.Message{Chat: anaJID, ID: "m1"}, g)
	if c.Title != "Trilha" || c.URL != "invite:"+anaJID+"|m1" || len(c.Lines) != 2 {
		t.Fatalf("%+v", c)
	}
	g.InviteExpiration = proto.Int64(1)
	if c := inviteCard(&ipc.Message{}, g); c.Lines[1] != "convite vencido" {
		t.Fatalf("%+v", c)
	}
}

// Os envelopes que o whatsmeow passou a desembrulhar sozinho (GroupMentioned,
// AudioSticker, Spoiler: IsGroupMentioned, IsAudioSticker, IsSpoiler) também
// chegam ao zapterm sem desembrulhar, por histórico ou dentro de outro envelope:
// o conteúdo aparece em qualquer dos dois casos, e o envelope vazio vira marcador.
func TestEnvelopesQueOWhatsmeowDesembrulha(t *testing.T) {
	dentro := &waE2E.Message{Conversation: proto.String("oi, tudo bem?")}
	envelopes := map[string]*waE2E.Message{
		"mencionado no grupo": {GroupMentionedMessage: &waE2E.FutureProofMessage{Message: dentro}},
		"figurinha com áudio": {AudioStickerMessage: &waE2E.FutureProofMessage{Message: dentro}},
		"spoiler":             {SpoilerMessage: &waE2E.FutureProofMessage{Message: dentro}},
	}
	for nome, m := range envelopes {
		for forma, msg := range map[string]*waE2E.Message{
			"solto":            m,
			"dentro de outro":  {EphemeralMessage: &waE2E.FutureProofMessage{Message: m}},
			"já desembrulhado": dentro,
		} {
			if kind, text := describe(msg); kind != "text" || text != "oi, tudo bem?" {
				t.Errorf("%s (%s): %q %q", nome, forma, kind, text)
			}
		}
	}
	if kind, text := describe(&waE2E.Message{AudioStickerMessage: &waE2E.FutureProofMessage{}}); kind != "other" || !strings.Contains(text, "figurinha com áudio") {
		t.Errorf("envelope vazio: %q %q", kind, text)
	}
}
