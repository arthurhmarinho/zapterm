package wa

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/gcmutil"
	"go.mau.fi/whatsmeow/util/hkdfutil"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

const (
	tEvento = waE2E.SecretEncryptedMessage_EVENT_EDIT
	tTexto  = waE2E.SecretEncryptedMessage_MESSAGE_EDIT
	tEnq    = waE2E.SecretEncryptedMessage_POLL_EDIT
	tOpcao  = waE2E.SecretEncryptedMessage_POLL_ADD_OPTION
)

func cifrada(tipo waE2E.SecretEncryptedMessage_SecretEncType, alvo string) *waE2E.Message {
	return &waE2E.Message{SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{SecretEncType: tipo.Enum(),
		TargetMessageKey: &waCommon.MessageKey{ID: proto.String(alvo), FromMe: proto.Bool(true)}}}
}

func opcoes(nomes ...string) (out []*waE2E.PollCreationMessage_Option) {
	for _, n := range nomes {
		out = append(out, &waE2E.PollCreationMessage_Option{OptionName: proto.String(n)})
	}
	return
}

func enquete(nome string, aberta bool, fim time.Time, ops ...string) *waE2E.Message {
	p := &waE2E.PollCreationMessage{Name: proto.String(nome), Options: opcoes(ops...), AllowAddOption: proto.Bool(aberta)}
	if !fim.IsZero() {
		p.EndTime = proto.Int64(fim.Unix())
	}
	return &waE2E.Message{PollCreationMessageV3: p, MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte("original")}}
}

func novaOpcao(nome, alvo string) *waE2E.Message {
	a := &waE2E.PollAddOptionMessage{AddOption: opcoes(nome)[0]}
	if alvo != "" {
		a.PollCreationMessageKey = &waCommon.MessageKey{ID: proto.String(alvo)}
	}
	return &waE2E.Message{PollAddOptionMessage: a}
}

func edicao(alvo string, m *waE2E.Message) *waE2E.Message {
	pm := &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: m}
	if alvo != "" {
		pm.Key = &waCommon.MessageKey{ID: proto.String(alvo)}
	}
	return &waE2E.Message{ProtocolMessage: pm}
}

func nomes(p *waE2E.PollCreationMessage) (out []string) {
	for _, o := range p.GetOptions() {
		out = append(out, o.GetOptionName())
	}
	return
}

func TestEdicaoCifrada(t *testing.T) {
	ctx := context.Background()
	agora := time.Now()
	festa := func(n string) *waE2E.Message {
		return &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: proto.String(n), StartTime: proto.Int64(1900000000)},
			MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: []byte("novo")}}
	}
	aberta := enquete("Onde?", true, time.Time{}, "a", "b")
	cheia := enquete("Onde?", true, time.Time{}, "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12")
	casos := []struct {
		nome  string
		orig  *waE2E.Message
		tipo  waE2E.SecretEncryptedMessage_SecretEncType
		quem  types.JID // ana escreveu a original
		claro *waE2E.Message
		err   error
		muda  bool
	}{
		{"texto", textoE2E("oi"), tTexto, ana, textoE2E("novo"), nil, true},
		{"texto como ProtocolMessage", textoE2E("oi"), tTexto, ana, edicao("alvo", textoE2E("novo")), nil, true},
		{"texto, ProtocolMessage sem chave", textoE2E("oi"), tTexto, ana, edicao("", textoE2E("novo")), nil, true},
		{"texto de outra pessoa", textoE2E("oi"), tTexto, bia, textoE2E("novo"), nil, false},
		{"admin também não edita", textoE2E("oi"), tTexto, caio, textoE2E("novo"), nil, false},
		{"chave para outra mensagem", textoE2E("oi"), tTexto, ana, edicao("outra", textoE2E("novo")), nil, false},
		{"sem segredo", textoE2E("oi"), tTexto, ana, nil, whatsmeow.ErrOriginalMessageSecretNotFound, false},
		{"texto vira evento", textoE2E("oi"), tTexto, ana, festa("x"), nil, false},
		{"remoção disfarçada", textoE2E("oi"), tTexto, ana, revogar("alvo"), nil, false},
		{"vazio", textoE2E("oi"), tTexto, ana, &waE2E.Message{}, nil, false},
		{"tipo que não edita", textoE2E("oi"), waE2E.SecretEncryptedMessage_MESSAGE_SCHEDULE, ana, textoE2E("novo"), nil, false},
		{"evento", festa("Festa"), tEvento, ana, festa("Festa nova"), nil, true},
		{"evento de outra pessoa", festa("Festa"), tEvento, bia, festa("x"), nil, false},
		{"evento vira texto", festa("Festa"), tEvento, ana, textoE2E("x"), nil, false},
		{"evento vira enquete", festa("Festa"), tEvento, ana, aberta, nil, false},
		{"enquete", aberta, tEnq, ana, enquete("Quando?", true, time.Time{}, "a", "b", "c"), nil, true},
		{"enquete em outra versão", aberta, tEnq, ana, &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{Name: proto.String("q"), Options: opcoes("a")}}, nil, true},
		{"enquete de outra pessoa", aberta, tEnq, bia, enquete("x", true, time.Time{}, "a"), nil, false},
		{"enquete vira evento", aberta, tEnq, ana, festa("x"), nil, false},
		{"opção, por outra pessoa", aberta, tOpcao, bia, novaOpcao("c", "alvo"), nil, true},
		{"opção sem chave", aberta, tOpcao, bia, novaOpcao("c", ""), nil, true},
		{"opção como ProtocolMessage", aberta, tOpcao, bia, edicao("alvo", novaOpcao("c", "alvo")), nil, true},
		{"opção para outra enquete", aberta, tOpcao, bia, novaOpcao("c", "outra"), nil, false},
		{"opção repetida", aberta, tOpcao, bia, novaOpcao(" b ", ""), nil, false},
		{"opção vazia", aberta, tOpcao, bia, novaOpcao(" ", ""), nil, false},
		{"opção enorme", aberta, tOpcao, bia, novaOpcao(strings.Repeat("x", 300), ""), nil, false},
		{"opção além do limite", cheia, tOpcao, bia, novaOpcao("13", ""), nil, false},
		{"opção não permitida", enquete("q", false, time.Time{}, "a", "b"), tOpcao, bia, novaOpcao("c", ""), nil, false},
		{"opção não permitida nem ao autor", enquete("q", false, time.Time{}, "a", "b"), tOpcao, ana, novaOpcao("c", ""), nil, false},
		{"enquete encerrada", enquete("q", true, agora.Add(-time.Hour), "a", "b"), tOpcao, bia, novaOpcao("c", ""), nil, false},
		{"enquete que ainda vai encerrar", enquete("q", true, agora.Add(time.Hour), "a", "b"), tOpcao, bia, novaOpcao("c", ""), nil, true},
		{"opção em mensagem de texto", textoE2E("oi"), tOpcao, bia, novaOpcao("c", ""), nil, false},
		{"opção que muda a pergunta", aberta, tOpcao, bia, textoE2E("x"), nil, false},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			d, _ := daemonComGrupo(t)
			limparGrupo(t, d)
			comCache(t, d, caio)
			d.onMessage(ctx, evento("alvo", de(grupoJID, ana), agora.Add(-time.Minute), c.orig), true)
			_, antes := mensagem(t, d, grupoJID, "alvo")
			d.decSecretFn = func(context.Context, *events.Message) (*waE2E.Message, error) { return c.claro, c.err }
			d.onMessage(ctx, evento("x", de(grupoJID, c.quem), agora, cifrada(c.tipo, "alvo")), true)
			m, depois := mensagem(t, d, grupoJID, "alvo")
			if proto.Equal(antes, depois) == c.muda {
				t.Fatalf("mudou %v: %v", !c.muda, depois)
			}
			if _, _, err := d.st.Message(grupoJID.String(), "x"); err == nil {
				t.Fatal("virou mensagem")
			}
			if !c.muda {
				return
			}
			if s := antes.GetMessageContextInfo().GetMessageSecret(); string(depois.GetMessageContextInfo().GetMessageSecret()) != string(s) {
				t.Fatalf("o segredo mudou: %q", depois.GetMessageContextInfo().GetMessageSecret())
			}
			switch c.tipo {
			case tTexto:
				if m.Text != "novo" || !m.Edited {
					t.Fatalf("%+v", m)
				}
			case tEvento:
				if !strings.Contains(m.Text, "Festa nova") || depois.GetEventMessage().GetName() != "Festa nova" {
					t.Fatalf("%+v", m)
				}
			case tOpcao:
				if got := nomes(pollOf(depois)); !slices.Equal(got, []string{"a", "b", "c"}) || m.Edited ||
					pollOf(depois).GetName() != pollOf(antes).GetName() {
					t.Fatalf("%v %+v", got, m)
				}
			}
		})
	}
}

// Os votos e as respostas seguem valendo depois da edição.
func TestEdicaoCifradaMantemOsVotos(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonComGrupo(t)
	chat := grupoJID.String()
	d.onMessage(ctx, evento("alvo", de(grupoJID, ana), time.Now(), enquete("q", true, time.Time{}, "a", "b")), true)
	_, _ = d.st.SetPollVote(chat, "alvo", bia.String(), hexHashes(whatsmeow.HashPollOptions([]string{"b"})), 1)
	d.decSecretFn = func(context.Context, *events.Message) (*waE2E.Message, error) { return novaOpcao("c", ""), nil }
	d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), cifrada(tOpcao, "alvo")), true)
	d.decSecretFn = func(context.Context, *events.Message) (*waE2E.Message, error) {
		return enquete("nova", true, time.Time{}, "a", "b", "c"), nil
	}
	d.onMessage(ctx, evento("y", de(grupoJID, ana), time.Now(), cifrada(tEnq, "alvo")), true)
	m, _, _ := d.st.Message(chat, "alvo")
	one := []ipc.Message{m}
	d.fillCards(one)
	c := one[0].Card
	if c == nil || c.Title != "nova" || len(c.Options) != 3 || c.Options[1].Votes != 1 || c.Voters != 1 {
		t.Fatalf("%+v", c)
	}
	ev := func(n string) *waE2E.Message {
		return &waE2E.Message{EventMessage: &waE2E.EventMessage{Name: proto.String(n)}}
	}
	d.onMessage(ctx, evento("ev", de(grupoJID, ana), time.Now(), ev("Festa")), true)
	d.saveRSVP(chat, "ev", bia.String(), &waE2E.EventResponseMessage{Response: waE2E.EventResponseMessage_GOING.Enum()}, 1)
	d.decSecretFn = func(context.Context, *events.Message) (*waE2E.Message, error) { return ev("Outra"), nil }
	d.onMessage(ctx, evento("z", de(grupoJID, ana), time.Now(), cifrada(tEvento, "ev")), true)
	m, _, _ = d.st.Message(chat, "ev")
	one = []ipc.Message{m}
	d.fillCards(one)
	if c := one[0].Card; c == nil || c.Title != "Outra" || c.Options[0].Votes != 1 {
		t.Fatalf("%+v", c)
	}
}

// Antes do alvo: fica cifrada à espera e passa pela mesma autorização.
func TestEdicaoCifradaAntesDoAlvo(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonComGrupo(t)
	n := 0
	d.decSecretFn = func(_ context.Context, e *events.Message) (*waE2E.Message, error) {
		n++
		return textoE2E("de " + e.Info.Sender.User), nil
	}
	d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), cifrada(tTexto, "alvo")), true)
	d.onMessage(ctx, evento("y", de(grupoJID, ana), time.Now(), cifrada(tTexto, "alvo")), true)
	if n != 0 {
		t.Fatal("decifrou sem o alvo")
	}
	d.onMessage(ctx, evento("alvo", de(grupoJID, ana), time.Now(), textoE2E("oi")), true)
	if m, _ := mensagem(t, d, grupoJID, "alvo"); m.Text != "de "+ana.User || n != 1 {
		t.Fatalf("%+v %d", m, n)
	}
}

// De verdade: cifra como quem edita e decifra pelo whatsmeow.
func TestEdicaoCifradaDeVerdade(t *testing.T) {
	ctx := context.Background()
	d, _ := daemonComGrupo(t)
	segredo := make([]byte, 32)
	for i := range segredo {
		segredo[i] = byte(i)
	}
	d.onMessage(ctx, evento("alvo", de(grupoJID, ana), time.Now(), textoE2E("oi")), true)
	cifrar := func(quem types.JID, texto string) *waE2E.Message {
		t.Helper()
		plain, _ := proto.Marshal(edicao("alvo", textoE2E(texto)))
		ct, iv, err := d.cli.DangerousInternals().EncryptMsgSecret(ctx, quem, grupoJID, ana, "alvo", whatsmeow.EncSecretMessageEdit, plain)
		if err != nil {
			t.Fatal(err)
		}
		m := cifrada(tTexto, "alvo")
		k := m.SecretEncryptedMessage
		k.EncPayload, k.EncIV = ct, iv
		k.TargetMessageKey.FromMe, k.TargetMessageKey.Participant = proto.Bool(false), proto.String(ana.String())
		return m
	}
	if err := d.cli.Store.MsgSecrets.PutMessageSecret(ctx, grupoJID, ana, "alvo", segredo); err != nil {
		t.Fatal(err)
	}
	// Bia conhece o segredo e cifra certinho; ainda assim não é dela.
	d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), cifrar(bia, "forjada")), true)
	if m, _ := mensagem(t, d, grupoJID, "alvo"); m.Text != "oi" {
		t.Fatalf("decifrar valeu como autoria: %+v", m)
	}
	// Cifra de uma, remetente de outra: nem decifra.
	d.onMessage(ctx, evento("w", de(grupoJID, ana), time.Now(), cifrar(bia, "trocada")), true)
	if m, _ := mensagem(t, d, grupoJID, "alvo"); m.Text != "oi" {
		t.Fatalf("%+v", m)
	}
	d.onMessage(ctx, evento("y", de(grupoJID, ana), time.Now(), cifrar(ana, "novo de verdade")), true)
	if m, pm := mensagem(t, d, grupoJID, "alvo"); m.Text != "novo de verdade" || pm.GetConversation() != "novo de verdade" {
		t.Fatalf("%+v", m)
	}
	// Sem o segredo: nada muda nem quebra.
	d.onMessage(ctx, evento("b", de(grupoJID, ana), time.Now(), textoE2E("sem chave")), true)
	m2 := cifrar(ana, "x")
	m2.SecretEncryptedMessage.TargetMessageKey.ID = proto.String("b")
	d.onMessage(ctx, evento("z", de(grupoJID, ana), time.Now(), m2), true)
	if m, _ := mensagem(t, d, grupoJID, "b"); m.Text != "sem chave" {
		t.Fatalf("%+v", m)
	}
}

// Guarda: todo tipo cifrado do whatsmeow tem destino declarado.
func TestTodoTipoCifradoTemDestino(t *testing.T) {
	for n, nome := range waE2E.SecretEncryptedMessage_SecretEncType_name {
		if _, ok := secretEdits[waE2E.SecretEncryptedMessage_SecretEncType(n)]; !ok {
			t.Errorf("%s não está em secretEdits", nome)
		}
	}
	for _, k := range []string{"secretEncryptedMessage", "pollAddOptionMessage"} {
		if !strings.Contains(msgFields[k], "applySecret") {
			t.Error(errors.New(fmt.Sprint(k, ": ", msgFields[k])))
		}
	}
}

// cifraComSegredo cifra plain como o WhatsApp faz numa edição com segredo: a chave
// sai do segredo da mensagem original, do ID e dos dois remetentes, e do nome do
// tipo ("Poll Edit", "Poll Add Option"...). Espelha o gerador do whatsmeow
// (msgsecret.go), para o teste usar a decifragem de verdade.
func cifraComSegredo(t *testing.T, segredo []byte, tipo whatsmeow.MsgSecretType, idOrig string, autor, quem types.JID, plain *waE2E.Message) (payload, iv []byte) {
	t.Helper()
	b, err := proto.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	info := []byte(idOrig + autor.ToNonAD().String() + quem.ToNonAD().String() + string(tipo))
	iv = make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	payload, err = gcmutil.Encrypt(hkdfutil.SHA256(segredo, nil, info, 32), iv, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	return payload, iv
}

// De ponta a ponta, sem o decifrador falso: a opção nova chega cifrada com a
// chave "Poll Add Option" e entra na enquete. Antes do whatsmeow trocar a chave
// (db67220) a biblioteca decifrava POLL_ADD_OPTION com a de "Poll Edit", e o
// zapterm nunca conseguia ler a opção.
func TestOpcaoDeEnqueteDecifradaDePontaAPonta(t *testing.T) {
	ctx := context.Background()
	segredo := []byte("segredo-da-enquete-com-32-bytes!")
	casos := []struct {
		nome string
		tipo whatsmeow.MsgSecretType
		muda bool
	}{
		{"chave Poll Add Option", whatsmeow.EncSecretPollAddOption, true},
		{"chave Poll Edit não vale para opção", whatsmeow.EncSecretPollEdit, false},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			d, _ := daemonComGrupo(t)
			limparGrupo(t, d)
			comCache(t, d, caio)
			orig := enquete("Onde?", true, time.Time{}, "a", "b")
			orig.MessageContextInfo.MessageSecret = segredo
			d.onMessage(ctx, evento("alvo", de(grupoJID, ana), time.Now().Add(-time.Minute), orig), true)
			// O whatsmeow guarda o segredo ao receber a original.
			if err := d.cli.Store.MsgSecrets.PutMessageSecret(ctx, grupoJID, ana, "alvo", segredo); err != nil {
				t.Fatal(err)
			}
			_, antes := mensagem(t, d, grupoJID, "alvo")

			payload, iv := cifraComSegredo(t, segredo, c.tipo, "alvo", ana, bia, novaOpcao("c", ""))
			enc := &waE2E.Message{SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{
				SecretEncType: tOpcao.Enum(),
				TargetMessageKey: &waCommon.MessageKey{RemoteJID: proto.String(grupoJID.String()), FromMe: proto.Bool(false),
					ID: proto.String("alvo"), Participant: proto.String(ana.String())},
				EncPayload: payload, EncIV: iv}}
			d.onMessage(ctx, evento("x", de(grupoJID, bia), time.Now(), enc), true)

			_, depois := mensagem(t, d, grupoJID, "alvo")
			if got := nomes(pollOf(depois)); c.muda {
				if !slices.Equal(got, []string{"a", "b", "c"}) {
					t.Fatalf("opções: %v", got)
				}
			} else if !proto.Equal(antes, depois) {
				t.Fatalf("a chave errada mudou a enquete: %v", got)
			}
		})
	}
}
