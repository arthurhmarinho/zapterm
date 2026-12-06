package wa

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// O conteúdo de uma mensagem mora num dos ~115 campos do waE2E.Message. Os
// que o zapterm desenha direto estão em describe; aqui ficam os outros:
// envelopes, mensagens de empresa, pedidos, convites, pagamentos. msgFields
// classifica todos: um campo novo do WhatsApp quebra o teste, em vez de fazer
// a mensagem sumir calada.

// Como cada campo é tratado.
const (
	fieldShow   = "mostra"   // texto ou mídia
	fieldMark   = "marcador" // "[pagamento]": existe, o conteúdo fica no celular
	fieldUnwrap = "desembrulha"
	// "silencioso: motivo": não é conteúdo (protocolo, ou muda outra mensagem).
)

var msgFields = map[string]string{
	"conversation": fieldShow, "extendedTextMessage": fieldShow, "imageMessage": fieldShow, "videoMessage": fieldShow,
	"ptvMessage": fieldShow, "audioMessage": fieldShow, "documentMessage": fieldShow, "stickerMessage": fieldShow,
	"contactMessage": fieldShow, "contactsArrayMessage": fieldShow, "locationMessage": fieldShow,
	"liveLocationMessage": fieldShow, "eventMessage": fieldShow, "pollCreationMessage": fieldShow,
	"pollCreationMessageV2": fieldShow, "pollCreationMessageV3": fieldShow, "pollCreationMessageV4": fieldShow,
	"pollCreationMessageV5": fieldShow, "pollCreationMessageV6": fieldShow,
	"interactiveMessage": fieldShow, "interactiveResponseMessage": fieldShow, "buttonsMessage": fieldShow,
	"buttonsResponseMessage": fieldShow, "templateMessage": fieldShow, "templateButtonReplyMessage": fieldShow,
	"listMessage": fieldShow, "listResponseMessage": fieldShow, "highlyStructuredMessage": fieldShow,
	"productMessage": fieldShow, "orderMessage": fieldShow, "groupInviteMessage": fieldShow, "commentMessage": fieldShow,
	"questionResponseMessage": fieldShow, "statusQuestionAnswerMessage": fieldShow, "statusQuotedMessage": fieldShow,
	"richResponseMessage": fieldShow,

	"statusMentionMessage": fieldMark, "groupStatusMentionMessage": fieldMark, "sendPaymentMessage": fieldMark,
	"requestPaymentMessage": fieldMark, "declinePaymentRequestMessage": fieldMark, "cancelPaymentRequestMessage": fieldMark,
	"paymentInviteMessage": fieldMark, "paymentReminderMessage": fieldMark, "paymentDetailsMessage": fieldMark,
	"splitPaymentMessage": fieldMark, "splitPaymentUpdateMessage": fieldMark, "invoiceMessage": fieldMark,
	"scheduledCallCreationMessage": fieldMark, "scheduledCallEditMessage": fieldMark, "callLogMesssage": fieldMark,
	"bcallMessage": fieldMark, "newsletterAdminInviteMessage": fieldMark, "newsletterFollowerInviteMessageV2": fieldMark,
	"stickerPackMessage": fieldMark, "pollResultSnapshotMessage": fieldMark, "pollResultSnapshotMessageV3": fieldMark,
	"eventInviteMessage": fieldMark, "musicMessage": fieldMark, "placeholderMessage": fieldMark,
	"requestPhoneNumberMessage": fieldMark, "requestLocationMessage": fieldMark, "encCommentMessage": fieldMark,
	"conditionalRevealMessage": fieldMark, "instantImageMessage": fieldMark,
	"instantVideoMessage": fieldMark, "newsletterScheduledMessage": fieldMark,

	"deviceSentMessage": fieldUnwrap, "ephemeralMessage": fieldUnwrap, "viewOnceMessage": fieldUnwrap,
	"viewOnceMessageV2": fieldUnwrap, "viewOnceMessageV2Extension": fieldUnwrap, "documentWithCaptionMessage": fieldUnwrap,
	"editedMessage": fieldUnwrap, "botInvokeMessage": fieldUnwrap, "lottieStickerMessage": fieldUnwrap,
	"audioStickerMessage":   fieldUnwrap,
	"groupMentionedMessage": fieldUnwrap, "groupStatusMessage": fieldUnwrap, "groupStatusMessageV2": fieldUnwrap,
	"associatedChildMessage": fieldUnwrap, "questionMessage": fieldUnwrap, "questionReplyMessage": fieldUnwrap,
	"spoilerMessage": fieldUnwrap, "botForwardedMessage": fieldUnwrap, "botTaskMessage": fieldUnwrap,
	"statusAddYours": fieldUnwrap, "limitSharingMessage": fieldUnwrap, "newsletterAdminProfileMessage": fieldUnwrap,
	"newsletterAdminProfileStatusMessage": fieldUnwrap,

	"senderKeyDistributionMessage":               "silencioso: chave de grupo, viaja junto do conteúdo",
	"fastRatchetKeySenderKeyDistributionMessage": "silencioso: chave de grupo",
	"groupRootKeyShare":                          "silencioso: chave de grupo",
	"rootSecretDistributeMessage":                "silencioso: chave",
	"messageContextInfo":                         "silencioso: metadados do conteúdo",
	"statusLinkPreviewMetadata":                  "silencioso: metadados do status",
	"chat":                                       "silencioso: metadados da conversa",
	"call":                                       "silencioso: sinalização; a linha sai dos eventos de chamada",
	"protocolMessage":                            "silencioso: apagar, editar e ajustes (onChange, onEphemeralSetting)",
	"reactionMessage":                            "silencioso: vai para a mensagem reagida (onChange)",
	"encReactionMessage":                         "silencioso: vai para a mensagem reagida (onEncReaction)",
	"pollUpdateMessage":                          "silencioso: voto, vai para a enquete (onPollVote)",
	"pollAddOptionMessage":                       "silencioso: opção nova da enquete; chega dentro de secretEncryptedMessage (applySecret)",
	"pollCreationOptionImageMessage":             "silencioso: imagem de uma opção da enquete",
	"encEventResponseMessage":                    "silencioso: resposta, vai para o evento (onEventResponse)",
	"eventCoverImage":                            "silencioso: capa do evento",
	"keepInChatMessage":                          "silencioso: salva outra mensagem (onKeepInChat)",
	"pinInChatMessage":                           "silencioso: fixa outra mensagem (onPinMessage)",
	"secretEncryptedMessage":                     "silencioso: edição cifrada, vai para a mensagem editada (onChange, applySecret)",
	"albumMessage":                               "silencioso: cabeçalho do álbum; as fotos vêm em seguida",
	"stickerSyncRmrMessage":                      "silencioso: sincronia de figurinhas",
	"messageHistoryBundle":                       "silencioso: pacote de histórico do grupo",
	"messageHistoryNotice":                       "silencioso: aviso do pacote de histórico",
	"statusNotificationMessage":                  "silencioso: aviso sobre um status",
	"statusStickerInteractionMessage":            "silencioso: reação a um status",
	"requestLocationUpdateMessage":               "silencioso: andamento de um pedido de localização",
	"vpcRequestMessage":                          "silencioso: protocolo",
	"acp2SettingMessage":                         "silencioso: protocolo",
	"botPlatformRegistrationSuccessMessage":      "silencioso: protocolo",
	"botGroupParticipantMessage":                 "silencioso: protocolo",
}

// hiddenAssociations: filhas que repetem ou enfeitam outra mensagem (a versão
// em HD, a foto animada, a capa do evento); mostrar duplicaria.
var hiddenAssociations = map[waE2E.MessageAssociation_AssociationType]bool{
	waE2E.MessageAssociation_EVENT_COVER_IMAGE: true, waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD: true,
	waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD: true, waE2E.MessageAssociation_MEDIA_POLL: true,
	waE2E.MessageAssociation_MOTION_PHOTO: true, waE2E.MessageAssociation_STICKER_ANNOTATION: true,
	waE2E.MessageAssociation_HEVC_VIDEO_DUAL_UPLOAD: true, waE2E.MessageAssociation_AV1_VIDEO_DUAL_UPLOAD: true,
	waE2E.MessageAssociation_STREAMED_HD_VIDEO_DUAL_UPLOAD: true,
	waE2E.MessageAssociation_ORIGINAL_VIDEO_DUAL_UPLOAD:    true,
	waE2E.MessageAssociation_ORIGINAL_IMAGE_DUAL_UPLOAD:    true,
	waE2E.MessageAssociation_STATUS_REACTION:               true,
}

// unwrapContent tira os envelopes (recado de status do grupo, resposta a
// pergunta, filha de álbum…) até o conteúdo. nil = não é para mostrar.
func unwrapContent(m *waE2E.Message) *waE2E.Message {
	for range 8 {
		if m == nil {
			return nil
		}
		inner, child := innerMessage(m)
		if inner == nil {
			return m
		}
		ctx := inner.GetMessageContextInfo()
		if child && hiddenAssociations[ctx.GetMessageAssociation().GetAssociationType()] {
			return nil
		}
		if ctx == nil && m.GetMessageContextInfo() != nil {
			inner = proto.Clone(inner).(*waE2E.Message)
			inner.MessageContextInfo = m.GetMessageContextInfo() // o segredo e o prazo ficam no de fora
		}
		m = inner
	}
	return m
}

func innerMessage(m *waE2E.Message) (inner *waE2E.Message, child bool) {
	if in := m.GetDeviceSentMessage().GetMessage(); in != nil {
		return in, false
	}
	if in := m.GetAssociatedChildMessage().GetMessage(); in != nil {
		return in, true
	}
	for _, w := range []*waE2E.FutureProofMessage{
		m.GetEphemeralMessage(), m.GetViewOnceMessage(), m.GetViewOnceMessageV2(), m.GetViewOnceMessageV2Extension(),
		m.GetDocumentWithCaptionMessage(), m.GetEditedMessage(), m.GetBotInvokeMessage(), m.GetLottieStickerMessage(),
		m.GetAudioStickerMessage(),
		m.GetGroupMentionedMessage(), m.GetGroupStatusMessage(), m.GetGroupStatusMessageV2(), m.GetQuestionMessage(),
		m.GetQuestionReplyMessage(), m.GetSpoilerMessage(), m.GetBotForwardedMessage(), m.GetBotTaskMessage(),
		m.GetStatusAddYours(), m.GetLimitSharingMessage(), m.GetNewsletterAdminProfileMessage(),
		m.GetNewsletterAdminProfileStatusMessage(),
	} {
		if in := w.GetMessage(); in != nil {
			return in, false
		}
	}
	return nil, false
}

// describeMore descreve os tipos que não têm desenho próprio em describe.
func describeMore(m *waE2E.Message) (kind, text string) {
	mark := func(label string, details ...string) (string, string) {
		if d := joinNonEmpty(" · ", details...); d != "" {
			label += ": " + oneLineText(d)
		}
		return "other", "[" + label + "]"
	}
	body := func(fallback string, parts ...string) (string, string) {
		if t := joinNonEmpty("\n", parts...); t != "" {
			return "text", t
		}
		return "other", "[" + fallback + "]"
	}
	switch {
	case m.GetInteractiveMessage() != nil:
		return body("mensagem interativa", interactiveText(m.GetInteractiveMessage()))
	case m.GetInteractiveResponseMessage() != nil:
		return body("resposta de formulário", m.GetInteractiveResponseMessage().GetBody().GetText())
	case m.GetButtonsMessage() != nil:
		b := m.GetButtonsMessage()
		var opts []string
		for _, x := range b.GetButtons() {
			opts = append(opts, x.GetButtonText().GetDisplayText())
		}
		return body("mensagem com botões", b.GetText(), b.GetContentText(), b.GetFooterText(), buttonsLine(opts))
	case m.GetButtonsResponseMessage() != nil:
		return body("resposta de botão", m.GetButtonsResponseMessage().GetSelectedDisplayText())
	case m.GetTemplateMessage() != nil:
		return body("mensagem de empresa", templateText(m.GetTemplateMessage()))
	case m.GetHighlyStructuredMessage() != nil:
		h := m.GetHighlyStructuredMessage()
		return body("mensagem de empresa", templateText(h.GetHydratedHsm()), joinNonEmpty(" · ", h.GetParams()...))
	case m.GetTemplateButtonReplyMessage() != nil:
		return body("resposta de botão", m.GetTemplateButtonReplyMessage().GetSelectedDisplayText())
	case m.GetListMessage() != nil:
		l := m.GetListMessage()
		var opts []string
		for _, s := range l.GetSections() {
			for _, r := range s.GetRows() {
				opts = append(opts, r.GetTitle())
			}
		}
		return body("lista de opções", l.GetTitle(), l.GetDescription(), l.GetFooterText(), buttonsLine(opts))
	case m.GetListResponseMessage() != nil:
		l := m.GetListResponseMessage()
		return body("opção escolhida", l.GetTitle(), l.GetDescription())
	case m.GetProductMessage() != nil:
		p := m.GetProductMessage().GetProduct()
		price := money(p.GetPriceAmount1000(), 1000, p.GetCurrencyCode())
		if p.GetSalePriceAmount1000() > 0 {
			price = money(p.GetSalePriceAmount1000(), 1000, p.GetCurrencyCode())
		}
		kind, text = mark("produto", p.GetTitle(), price)
		return kind, joinNonEmpty("\n", text, p.GetDescription(), p.GetURL(), m.GetProductMessage().GetBody())
	case m.GetOrderMessage() != nil:
		o := m.GetOrderMessage()
		items := ""
		if n := o.GetItemCount(); n == 1 {
			items = "1 item"
		} else if n > 1 {
			items = fmt.Sprintf("%d itens", n)
		}
		kind, text = mark("pedido", o.GetOrderTitle(), items, money(o.GetTotalAmount1000(), 1000, o.GetTotalCurrencyCode()))
		return kind, joinNonEmpty("\n", text, o.GetMessage())
	case m.GetGroupInviteMessage() != nil:
		g := m.GetGroupInviteMessage()
		kind, text = mark("convite de grupo", g.GetGroupName())
		return kind, joinNonEmpty(" ", text, g.GetCaption())
	case m.GetCommentMessage() != nil:
		if k, t := describe(m.GetCommentMessage().GetMessage()); k != "" {
			return "text", "💬 " + t
		}
		return mark("comentário")
	case m.GetEncCommentMessage() != nil:
		return mark("comentário · veja no celular")
	case m.GetQuestionResponseMessage() != nil:
		return body("resposta a uma pergunta", m.GetQuestionResponseMessage().GetText())
	case m.GetStatusQuestionAnswerMessage() != nil:
		return body("resposta a uma pergunta do status", m.GetStatusQuestionAnswerMessage().GetText())
	case m.GetStatusQuotedMessage() != nil:
		return body("resposta a um status", m.GetStatusQuotedMessage().GetText())
	case m.GetRichResponseMessage() != nil:
		var parts []string
		for _, s := range m.GetRichResponseMessage().GetSubmessages() {
			parts = append(parts, s.GetMessageText())
		}
		return body("resposta de IA · veja no celular", parts...)

	case m.GetStatusMentionMessage() != nil:
		return mark("marcou você num status")
	case m.GetGroupStatusMentionMessage() != nil:
		return mark("marcou o grupo num status")
	case m.GetSendPaymentMessage() != nil:
		return mark("pagamento enviado", noteText(m.GetSendPaymentMessage().GetNoteMessage()))
	case m.GetRequestPaymentMessage() != nil:
		r := m.GetRequestPaymentMessage()
		amount := moneyOf(r.GetAmount())
		if amount == "" {
			amount = money(int64(r.GetAmount1000()), 1000, r.GetCurrencyCodeIso4217())
		}
		return mark("pedido de pagamento", amount, noteText(r.GetNoteMessage()))
	case m.GetDeclinePaymentRequestMessage() != nil:
		return mark("pedido de pagamento recusado")
	case m.GetCancelPaymentRequestMessage() != nil:
		return mark("pedido de pagamento cancelado")
	case m.GetPaymentInviteMessage() != nil:
		return mark("convite para pagamentos")
	case m.GetPaymentReminderMessage() != nil:
		r := m.GetPaymentReminderMessage()
		return mark("lembrete de pagamento", r.GetDescription(), moneyOf(r.GetAmount()))
	case m.GetPaymentDetailsMessage() != nil:
		p := m.GetPaymentDetailsMessage()
		return mark("pagamento", moneyOf(p.GetAmount()), p.GetPayeeName())
	case m.GetSplitPaymentMessage() != nil:
		s := m.GetSplitPaymentMessage()
		return mark("divisão de conta", s.GetDescription(), moneyOf(s.GetTotalAmount()))
	case m.GetSplitPaymentUpdateMessage() != nil:
		return mark("divisão de conta atualizada")
	case m.GetInvoiceMessage() != nil:
		return mark("fatura", m.GetInvoiceMessage().GetNote())
	case m.GetScheduledCallCreationMessage() != nil:
		c := m.GetScheduledCallCreationMessage()
		when := ""
		if ts := c.GetScheduledTimestampMS(); ts > 0 {
			when = time.UnixMilli(ts).Format("02/01 15:04")
		}
		return mark("chamada agendada", c.GetTitle(), when)
	case m.GetScheduledCallEditMessage() != nil:
		return mark("chamada agendada cancelada")
	case m.GetCallLogMesssage() != nil:
		c := m.GetCallLogMesssage()
		what := "chamada de voz"
		if c.GetIsVideo() {
			what = "chamada de vídeo"
		}
		dur := ""
		if s := c.GetDurationSecs(); s > 0 {
			dur = fmt.Sprintf("%d:%02d", s/60, s%60)
		}
		return mark(what, dur)
	case m.GetBcallMessage() != nil:
		return mark("transmissão de voz", m.GetBcallMessage().GetCaption())
	case m.GetNewsletterAdminInviteMessage() != nil:
		return mark("convite para administrar o canal", m.GetNewsletterAdminInviteMessage().GetNewsletterName())
	case m.GetNewsletterFollowerInviteMessageV2() != nil:
		return mark("convite para seguir o canal", m.GetNewsletterFollowerInviteMessageV2().GetNewsletterName())
	case m.GetNewsletterScheduledMessage() != nil:
		return mark("publicação agendada do canal")
	case m.GetStickerPackMessage() != nil:
		return mark("pacote de figurinhas", m.GetStickerPackMessage().GetName())
	case m.GetPollResultSnapshotMessage() != nil:
		return mark("resultado da enquete", m.GetPollResultSnapshotMessage().GetName())
	case m.GetPollResultSnapshotMessageV3() != nil:
		return mark("resultado da enquete", m.GetPollResultSnapshotMessageV3().GetName())
	case m.GetEventInviteMessage() != nil:
		e := m.GetEventInviteMessage()
		when := ""
		if ts := e.GetStartTime(); ts > 0 {
			when = time.Unix(ts, 0).Format("02/01 15:04")
		}
		return mark("convite para evento", e.GetEventTitle(), when, e.GetLocationName())
	case m.GetMusicMessage() != nil:
		return mark("música · ouça no celular")
	case m.GetPlaceholderMessage() != nil:
		return mark("mensagem disponível só no celular")
	case m.GetRequestPhoneNumberMessage() != nil:
		return mark("pediu o seu número de telefone")
	case m.GetRequestLocationMessage() != nil:
		return mark("pediu a sua localização")
	case m.GetConditionalRevealMessage() != nil:
		return mark("mensagem com revelação programada · veja no celular")
	case m.GetAudioStickerMessage() != nil:
		// Com conteúdo dentro, unwrapContent já o mostrou (o whatsmeow também o
		// desembrulha: IsAudioSticker); aqui só o envelope vazio.
		return mark("figurinha com áudio · veja no celular")
	case m.GetInstantImageMessage() != nil:
		return mark("foto instantânea · veja no celular")
	case m.GetInstantVideoMessage() != nil:
		return mark("vídeo instantâneo · veja no celular")
	}
	return "", ""
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

// buttonsLine: as opções que só o celular deixa tocar.
func buttonsLine(opts []string) string {
	if t := joinNonEmpty(" | ", opts...); t != "" {
		return "▸ " + t
	}
	return ""
}

func interactiveText(im *waE2E.InteractiveMessage) string {
	var opts []string
	for _, b := range im.GetNativeFlowMessage().GetButtons() {
		var p struct {
			DisplayText string `json:"display_text"`
			Title       string `json:"title"`
			URL         string `json:"url"`
			CopyCode    string `json:"copy_code"`
		}
		_ = json.Unmarshal([]byte(b.GetButtonParamsJSON()), &p)
		opts = append(opts, joinNonEmpty(" ", firstNonEmpty(p.DisplayText, p.Title), p.URL, p.CopyCode))
	}
	parts := []string{im.GetHeader().GetTitle(), im.GetHeader().GetSubtitle(), im.GetBody().GetText(),
		im.GetFooter().GetText(), buttonsLine(opts)}
	for _, c := range im.GetCarouselMessage().GetCards() {
		parts = append(parts, interactiveText(c))
	}
	return joinNonEmpty("\n", parts...)
}

func templateText(t *waE2E.TemplateMessage) string {
	h := t.GetHydratedTemplate()
	if h == nil {
		h = t.GetHydratedFourRowTemplate()
	}
	var opts []string
	for _, b := range h.GetHydratedButtons() {
		opts = append(opts, joinNonEmpty(" ", b.GetQuickReplyButton().GetDisplayText(),
			b.GetUrlButton().GetDisplayText(), b.GetUrlButton().GetURL(),
			b.GetCallButton().GetDisplayText(), b.GetCallButton().GetPhoneNumber()))
	}
	return joinNonEmpty("\n", h.GetHydratedTitleText(), h.GetHydratedContentText(), h.GetHydratedFooterText(),
		buttonsLine(opts), interactiveText(t.GetInteractiveMessageTemplate()))
}

func noteText(m *waE2E.Message) string {
	_, t := describe(m)
	return t
}

func moneyOf(m *waE2E.Money) string {
	offset := int64(m.GetOffset())
	if offset == 0 {
		offset = 1
	}
	return money(m.GetValue(), offset, m.GetCurrencyCode())
}

// money escreve o valor em unidades de 1/scale: money(12500, 1000, "BRL").
func money(v, scale int64, currency string) string {
	if v == 0 {
		return ""
	}
	if currency == "BRL" {
		currency = "R$"
	}
	s := strings.Replace(fmt.Sprintf("%.2f", float64(v)/float64(scale)), ".", ",", 1)
	return strings.TrimSpace(currency + " " + s)
}

// anyContextInfo acha o ContextInfo do conteúdo, seja qual for o tipo.
func anyContextInfo(m *waE2E.Message) *waE2E.ContextInfo {
	var found *waE2E.ContextInfo
	if m == nil {
		return nil
	}
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() != protoreflect.MessageKind || fd.IsList() || fd.IsMap() {
			return true
		}
		sub := v.Message()
		if cf := sub.Descriptor().Fields().ByName("contextInfo"); cf != nil && sub.Has(cf) {
			found, _ = sub.Get(cf).Message().Interface().(*waE2E.ContextInfo)
		}
		return found == nil
	})
	return found
}

// ---------- convite de grupo dentro da mensagem ----------

// inviteScheme marca, no lugar do link, o convite que veio numa mensagem:
// "invite:<conversa>|<id>". A TUI só devolve; quem lê a mensagem é o daemon.
const inviteScheme = "invite:"

func inviteCard(m *ipc.Message, g *waE2E.GroupInviteMessage) *ipc.Card {
	c := &ipc.Card{Type: "invite", Title: firstNonEmpty(g.GetGroupName(), "Grupo"), URL: inviteScheme + m.Chat + "|" + m.ID}
	if t := strings.TrimSpace(g.GetCaption()); t != "" {
		c.Lines = append(c.Lines, t)
	}
	if exp := g.GetInviteExpiration(); exp > 0 {
		when := time.Unix(exp, 0)
		if when.Before(time.Now()) {
			c.Lines = append(c.Lines, "convite vencido")
			return c
		}
		c.Lines = append(c.Lines, "vale até "+when.Format("02/01 15:04"))
	}
	return c
}
