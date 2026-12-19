package wa

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/avatar"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

func TestContatosSemConversa(t *testing.T) {
	d, _ := daemonQueAnota(t)
	ctx := context.Background()
	put := func(j types.JID, nome string) {
		t.Helper()
		if err := d.cli.Store.Contacts.PutContactName(ctx, j, nome, nome); err != nil {
			t.Fatal(err)
		}
	}
	biaLID := types.NewJID("100000000000002", types.HiddenUserServer)
	if err := d.cli.Store.LIDs.PutLIDMapping(ctx, biaLID, bia); err != nil {
		t.Fatal(err)
	}
	put(ana, "Ana") // já tem conversa (a do daemonSemSessao)
	put(bia, "Bia")
	put(biaLID, "Bia") // a mesma, pelo LID
	put(caio, "Ábaco")
	put(euJID, "Eu")
	trancada := types.NewJID("5511900000007", types.DefaultUserServer)
	put(trancada, "Trancada")
	_ = d.st.SetLocked(trancada.String(), true)
	_, _, _ = d.cli.Store.Contacts.PutPushName(ctx, types.NewJID("5511900000008", types.DefaultUserServer), "SóPerfil")
	got, err := d.contacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var nomes []string
	for _, c := range got {
		nomes = append(nomes, c.Name+" "+c.JID)
	}
	if want := []string{"Ábaco " + caio.String(), "Bia " + bia.String()}; !slices.Equal(nomes, want) {
		t.Fatalf("%v, quer %v", nomes, want)
	}
}

func TestTrocarATuaFoto(t *testing.T) {
	d, src, cli := daemonComFotos(t)
	src.set("1", nil)
	eu := euJID.String()
	pedirFoto(t, d, eu)
	type pedido struct {
		alvo types.JID
		jpg  []byte
	}
	var pedidos []pedido
	d.photoFn = func(_ context.Context, j types.JID, b []byte) (string, error) {
		pedidos = append(pedidos, pedido{j, b})
		return "2", nil
	}
	foto := filepath.Join(t.TempDir(), "eu.png")
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 300, 100)))
	_ = os.WriteFile(foto, buf.Bytes(), 0o600)
	set := func(v string) error {
		_, err := d.handle(1, ipc.Request{Op: ipc.OpSetMe, Text: "photo", Options: []string{v}})
		return err
	}
	src.set("2", nil)
	if err := set(foto); err != nil {
		t.Fatal(err)
	}
	// Sem alvo (a sua conta), JPEG quadrado.
	if len(pedidos) != 1 || !pedidos[0].alvo.IsEmpty() {
		t.Fatalf("alvo: %+v", pedidos)
	}
	im, err := jpeg.Decode(bytes.NewReader(pedidos[0].jpg))
	if err != nil || im.Bounds().Dx() != im.Bounds().Dy() || im.Bounds().Dx() == 0 {
		t.Fatalf("imagem: %v", err)
	}
	if got := jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second)); !slices.Contains(got, eu) {
		t.Fatalf("aviso: %v", got)
	}
	if err := set(""); err != nil {
		t.Fatal(err)
	}
	if len(pedidos) != 2 || pedidos[1].jpg != nil {
		t.Fatalf("remover: %+v", pedidos)
	}
	if md := pedirFoto(t, d, eu); md != nil {
		t.Fatalf("a foto removida continua: %+v", md)
	}
	// Arquivo que não é imagem: nada vai ao WhatsApp.
	ruim := filepath.Join(t.TempDir(), "x.txt")
	_ = os.WriteFile(ruim, []byte("oi"), 0o600)
	for _, p := range []string{ruim, "/nao/existe"} {
		if err := set(p); err == nil || len(pedidos) != 2 {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func TestGrupoSoDeAdmins(t *testing.T) {
	d, _ := daemonComGrupo(t)
	ctx := context.Background()
	chat := grupoJID.String()
	d.cli.Store.LID = types.NewADJID("200000000000002", 1, 7)
	info := &types.GroupInfo{}
	info.IsAnnounce = true
	n := 0
	d.groupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) { n++; return info, nil }
	estado := func() ipc.GroupState {
		t.Helper()
		s, err := d.groupState(ctx, chat)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	info.Participants = []types.GroupParticipant{{JID: ana, IsAdmin: true}, {JID: euJID}}
	if s := estado(); !s.Announce || s.Admin {
		t.Fatalf("%+v", s)
	}
	estado()
	if n != 1 {
		t.Fatalf("consultas: %d", n)
	}
	// Virou admin (o grupo conhece você pelo LID): vale na hora.
	info.Participants = []types.GroupParticipant{{JID: d.cli.Store.LID.ToNonAD(), IsAdmin: true}}
	d.onEvent(&events.GroupInfo{JID: grupoJID, Timestamp: time.Now(), Promote: []types.JID{euJID}})
	if s := estado(); !s.Admin {
		t.Fatalf("%+v", s)
	}
	info.IsAnnounce = false
	d.onEvent(&events.GroupInfo{JID: grupoJID, Timestamp: time.Now(), Announce: &types.GroupAnnounce{}})
	if s := estado(); s.Announce {
		t.Fatalf("%+v", s)
	}
}

// notificacoes anota o que seria mostrado.
func notificacoes(d *Daemon) func() []string {
	var mu sync.Mutex
	var out []string
	d.cfg.Privacy.Notifications, d.cfg.Privacy.NotifyPreview = true, true
	d.showFn = func(chat, title, body, _ string, replaces uint32, _ ...string) (uint32, error) {
		mu.Lock()
		defer mu.Unlock()
		out = append(out, fmt.Sprintf("%s|%s|%d", title, body, replaces))
		return 7, nil
	}
	return func() []string {
		time.Sleep(80 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		got := out
		out = nil
		return got
	}
}

func reacao(d *Daemon, chat, quem types.JID, alvo, emoji string) *events.Message {
	return &events.Message{Info: types.MessageInfo{ID: "r" + alvo + emoji, Timestamp: time.Now(),
		MessageSource: types.MessageSource{Chat: chat, Sender: quem, IsGroup: chat.Server == types.GroupServer}},
		Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String(emoji),
			Key: &waCommon.MessageKey{ID: proto.String(alvo)}, SenderTimestampMS: proto.Int64(time.Now().UnixMilli())}}}
}

func TestNotificacaoDeReacao(t *testing.T) {
	ctx := context.Background()
	montar := func() (*Daemon, func() []string) {
		d, _ := daemonComGrupo(t)
		d.avatars = newAvatars(&fotosFalsas{})
		d.avatars.limiter.Reset(time.Millisecond)
		for _, c := range []types.JID{ana, grupoJID} {
			g := c == grupoJID
			d.st.SaveMessage(ipc.Message{ID: "minha", Chat: c.String(), FromMe: true, TS: 2000, Kind: "text", Text: "oi"}, nil, g, false)
			d.st.SaveMessage(ipc.Message{ID: "dela", Chat: c.String(), Sender: ana.String(), TS: 2001, Kind: "text", Text: "olá"}, nil, g, false)
		}
		return d, notificacoes(d)
	}
	d, vistas := montar()
	d.onMessage(ctx, reacao(d, ana, ana, "minha", "❤️"), true)
	if got := vistas(); len(got) != 1 || got[0] != "Ana|Ana reagiu ❤️ à sua mensagem|0" {
		t.Fatalf("individual: %q", got)
	}
	d.onMessage(ctx, reacao(d, ana, ana, "minha", "👍"), true) // trocou: a mesma notificação
	if got := vistas(); len(got) != 1 || !strings.HasSuffix(got[0], "👍 à sua mensagem|7") {
		t.Fatalf("troca: %q", got)
	}
	if len(d.notif.pending) != 0 {
		t.Fatal("contou como mensagem nova")
	}
	d.onMessage(ctx, reacao(d, grupoJID, bia, "minha", "😂"), true)
	if got := vistas(); len(got) != 1 || got[0] != "Trilha|Bia reagiu 😂 à sua mensagem|0" {
		t.Fatalf("grupo: %q", got)
	}

	calada := map[string]func(*Daemon) (*events.Message, bool){
		"mensagem de outra pessoa": func(d *Daemon) (*events.Message, bool) { return reacao(d, ana, ana, "dela", "❤️"), true },
		"mensagem desconhecida":    func(d *Daemon) (*events.Message, bool) { return reacao(d, ana, ana, "x", "❤️"), true },
		"tirou a reação":           func(d *Daemon) (*events.Message, bool) { return reacao(d, ana, ana, "minha", ""), true },
		"do histórico":             func(d *Daemon) (*events.Message, bool) { return reacao(d, ana, ana, "minha", "❤️"), false },
		"a sua": func(d *Daemon) (*events.Message, bool) {
			e := reacao(d, ana, euJID, "minha", "❤️")
			e.Info.IsFromMe = true
			return e, true
		},
		"silenciada": func(d *Daemon) (*events.Message, bool) {
			_ = d.cli.Store.ChatSettings.PutMutedUntil(ctx, ana, time.Now().Add(time.Hour))
			return reacao(d, ana, ana, "minha", "❤️"), true
		},
		"arquivada": func(d *Daemon) (*events.Message, bool) {
			_ = d.cli.Store.ChatSettings.PutArchived(ctx, ana, true)
			return reacao(d, ana, ana, "minha", "❤️"), true
		},
		"trancada": func(d *Daemon) (*events.Message, bool) {
			_ = d.st.SetLocked(ana.String(), true)
			return reacao(d, ana, ana, "minha", "❤️"), true
		},
		"em foco": func(d *Daemon) (*events.Message, bool) {
			d.notif.setViewing(1, ana.String())
			return reacao(d, ana, ana, "minha", "❤️"), true
		},
		"notificações desligadas": func(d *Daemon) (*events.Message, bool) {
			d.cfg.Privacy.Notifications = false
			return reacao(d, ana, ana, "minha", "❤️"), true
		},
	}
	for nome, f := range calada {
		d, vistas := montar()
		e, live := f(d)
		d.onMessage(ctx, e, live)
		if got := vistas(); len(got) != 0 {
			t.Errorf("%s notificou: %q", nome, got)
		}
	}
	d, vistas = montar()
	d.cfg.Privacy.NotifyPreview = false
	d.onMessage(ctx, reacao(d, ana, ana, "minha", "❤️"), true)
	if got := vistas(); len(got) != 1 || got[0] != "Ana|Nova reação|0" {
		t.Fatalf("sem prévia: %q", got)
	}
}

// Reação cifrada (avisos de comunidade): mesmo fluxo da comum.
func TestReacaoCifrada(t *testing.T) {
	d, cli := daemonComGrupo(t)
	d.avatars = newAvatars(&fotosFalsas{})
	d.avatars.limiter.Reset(time.Millisecond)
	vistas := notificacoes(d)
	ctx := context.Background()
	chat := grupoJID.String()
	d.st.SaveMessage(ipc.Message{ID: "minha", Chat: chat, FromMe: true, TS: 2000, Kind: "text", Text: "aviso"}, nil, true, false)
	cifrada := func() *events.Message {
		return &events.Message{Info: types.MessageInfo{ID: "enc", Timestamp: time.Now(),
			MessageSource: types.MessageSource{Chat: grupoJID, Sender: bia, IsGroup: true}},
			Message: &waE2E.Message{EncReactionMessage: &waE2E.EncReactionMessage{
				TargetMessageKey: &waCommon.MessageKey{ID: proto.String("minha")}}}}
	}
	d.decReactFn = func(context.Context, *events.Message) (*waE2E.ReactionMessage, error) {
		return &waE2E.ReactionMessage{Text: proto.String("🙏")}, nil // sem a chave dentro
	}
	d.onMessage(ctx, cifrada(), true)
	if esperarEvento(cli, ipc.EvUpdate, time.Second) == nil {
		t.Fatal("a TUI não soube")
	}
	rs, _ := d.st.Reactions(chat, []string{"minha"}, d.me())
	if len(rs["minha"]) != 1 || rs["minha"][0].Emoji != "🙏" {
		t.Fatalf("%+v", rs)
	}
	if got := vistas(); len(got) != 1 {
		t.Fatalf("notificação: %q", got)
	}
	// Sem o segredo não dá: some calada, sem virar mensagem.
	d.decReactFn = func(context.Context, *events.Message) (*waE2E.ReactionMessage, error) {
		return nil, errors.New("sem segredo")
	}
	d.onMessage(ctx, cifrada(), true)
	if _, _, err := d.st.Message(chat, "enc"); err == nil {
		t.Fatal("virou mensagem")
	}
}

func TestDesconectarApagaOsRascunhos(t *testing.T) {
	d, _ := daemonQueAnota(t)
	d.stop = func() {}
	d.setStatus("online")
	f, err := paths.Drafts("5511900000000")
	if err != nil {
		t.Fatal(err)
	}
	outra, _ := paths.Drafts("5599")
	for _, p := range []string{f, outra} {
		_ = os.WriteFile(p, []byte("{}"), 0o600)
	}
	d.onLoggedOut(&events.LoggedOut{})
	if _, err := os.Stat(f); err == nil {
		t.Fatal("os rascunhos ficaram")
	}
	if _, err := os.Stat(outra); err != nil {
		t.Fatal("apagou os de outra conta")
	}
}

// Sem foto, a notificação leva o círculo com as iniciais do contato.
func TestNotificacaoSemFotoUsaIniciais(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	d, _ := daemonComGrupo(t)
	d.avatars = newAvatars(&fotosFalsas{})
	d.avatars.limiter.Reset(time.Millisecond)
	d.cfg.Privacy.Notifications = true
	var foto string
	d.showFn = func(_, _, _, photo string, _ uint32, _ ...string) (uint32, error) {
		foto = photo
		return 7, nil
	}
	d.notify(ipc.Message{ID: "x", Chat: ana.String(), Kind: "text", Text: "oi"}, ana, "Ana Lima")
	if want := avatar.File(ana.String(), "Ana Lima"); foto == "" || foto != want {
		t.Fatalf("foto %q, queria %q", foto, want)
	}
}

func TestFotoComSelo(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	foto := avatar.File("1@s.whatsapp.net", "Ana Lima")
	got := badgedPhoto(foto)
	if got == foto {
		t.Fatal("o selo não foi aplicado")
	}
	if again := badgedPhoto(foto); again != got {
		t.Fatal("deveria reaproveitar o arquivo do cache")
	}
	if p := badgedPhoto("/nao/existe.png"); p != "/nao/existe.png" {
		t.Fatalf("sem foto legível devolve a original: %q", p)
	}
}
