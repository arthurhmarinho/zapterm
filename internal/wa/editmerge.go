package wa

import (
	"bytes"
	"os"
	"path/filepath"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// mergeEdit monta o protobuf da mensagem editada: o conteúdo é o novo; a
// citação, o selo de encaminhada, o prazo de temporária, o segredo e o álbum
// são os da mensagem original, que a edição não repete. As menções são as do
// texto novo.
func mergeEdit(oldRaw []byte, content *waE2E.Message) *waE2E.Message {
	content = unwrapContent(content)
	if content == nil {
		return nil
	}
	out := proto.Clone(content).(*waE2E.Message)
	if out.MessageContextInfo != nil {
		out.MessageContextInfo.MessageSecret = nil // o que vale é o da original
	}
	var old waE2E.Message
	if len(oldRaw) == 0 || proto.Unmarshal(oldRaw, &old) != nil {
		return out
	}
	keepMediaFile(&old, out)
	if mci := old.GetMessageContextInfo(); mci != nil {
		out.MessageContextInfo = mci
	}
	newCI, oldCI := contextInfo(out), contextInfo(&old)
	if oldCI == nil {
		return out
	}
	ci := proto.Clone(oldCI).(*waE2E.ContextInfo)
	ci.MentionedJID, ci.GroupMentions, ci.NonJIDMentions = newCI.GetMentionedJID(), newCI.GetGroupMentions(), nil
	if newCI != nil {
		ci.NonJIDMentions = newCI.NonJIDMentions
	}
	if proto.Size(ci) > 0 {
		setContextInfo(out, ci)
	}
	return out
}

// keepMediaFile: a edição da legenda pode vir sem os dados do arquivo.
func keepMediaFile(old, out *waE2E.Message) {
	switch {
	case old.GetImageMessage() != nil && out.GetImageMessage() != nil && len(out.ImageMessage.MediaKey) == 0:
		caption := out.ImageMessage.Caption
		out.ImageMessage = proto.Clone(old.ImageMessage).(*waE2E.ImageMessage)
		out.ImageMessage.Caption = caption
	case old.GetVideoMessage() != nil && out.GetVideoMessage() != nil && len(out.VideoMessage.MediaKey) == 0:
		caption := out.VideoMessage.Caption
		out.VideoMessage = proto.Clone(old.VideoMessage).(*waE2E.VideoMessage)
		out.VideoMessage.Caption = caption
	case old.GetDocumentMessage() != nil && out.GetDocumentMessage() != nil && len(out.DocumentMessage.MediaKey) == 0:
		caption := out.DocumentMessage.Caption
		out.DocumentMessage = proto.Clone(old.DocumentMessage).(*waE2E.DocumentMessage)
		out.DocumentMessage.Caption = caption
	}
}

// setContextInfo põe o ContextInfo no conteúdo, seja qual for o tipo. Texto
// simples não tem onde guardar; vira ExtendedTextMessage.
func setContextInfo(m *waE2E.Message, ci *waE2E.ContextInfo) {
	if m.Conversation != nil {
		m.ExtendedTextMessage = &waE2E.ExtendedTextMessage{Text: m.Conversation, ContextInfo: ci}
		m.Conversation = nil
		return
	}
	if p := pollOf(m); p != nil {
		p.ContextInfo = ci
		return
	}
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() != protoreflect.MessageKind || fd.IsList() || fd.IsMap() || fd.Name() == "messageContextInfo" {
			return true
		}
		sub := v.Message()
		cf := sub.Descriptor().Fields().ByName("contextInfo")
		if cf == nil {
			return true
		}
		sub.Set(cf, protoreflect.ValueOfMessage(ci.ProtoReflect()))
		return false
	})
}

// mediaSHA identifica o arquivo da mensagem (nil se não tem).
func mediaSHA(m *waE2E.Message) []byte {
	switch {
	case m.GetImageMessage() != nil:
		return m.GetImageMessage().GetFileSHA256()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage().GetFileSHA256()
	case m.GetPtvMessage() != nil:
		return m.GetPtvMessage().GetFileSHA256()
	case m.GetAudioMessage() != nil:
		return m.GetAudioMessage().GetFileSHA256()
	case m.GetDocumentMessage() != nil:
		return m.GetDocumentMessage().GetFileSHA256()
	case m.GetStickerMessage() != nil:
		return m.GetStickerMessage().GetFileSHA256()
	}
	return nil
}

// dropStaleMedia tira do cache o que a edição deixou velho: as miniaturas
// embutidas (refeitas do protobuf) e, se o arquivo é outro, ele também.
func (d *Daemon) dropStaleMedia(chat, id string, oldRaw []byte, now *waE2E.Message) {
	var old waE2E.Message
	if len(oldRaw) > 0 && proto.Unmarshal(oldRaw, &old) == nil && !bytes.Equal(mediaSHA(&old), mediaSHA(now)) {
		d.dropMedia(chat, id)
		return
	}
	base, err := mediaBase(id)
	if err != nil {
		return
	}
	for _, suffix := range []string{".thumb.png", ".round.png", ".link.png"} {
		os.Remove(base + suffix)
	}
}

// dropMedia apaga do cache os arquivos da mensagem. O cache é por ID: se outra
// mensagem (de outra conversa) usa o mesmo, ficam.
func (d *Daemon) dropMedia(chat, id string) {
	base, err := mediaBase(id)
	if err != nil {
		return
	}
	file := filepath.Base(base)
	used, err := d.st.MediaInUse(chat, id, file, func(other string) bool {
		return safeName.ReplaceAllString(other, "_") == file
	})
	if err != nil {
		d.log.Warn("mídia da mensagem apagada", "err", err)
		return
	}
	if used {
		return
	}
	files, _ := filepath.Glob(base + ".*")
	for _, f := range files {
		if err := os.RemoveAll(f); err != nil {
			d.log.Warn("apagando mídia do cache", "err", err)
		}
	}
}
