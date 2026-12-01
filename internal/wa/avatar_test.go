package wa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// fotosFalsas responde no lugar do WhatsApp.
type fotosFalsas struct {
	mu    sync.Mutex
	id    string // foto atual; "" = sem foto
	full  string // ID da foto cheia; "" = o mesmo
	err   error
	calls int
	hook  func(call int) // roda dentro da busca, depois de escolhida a resposta
}

func (f *fotosFalsas) Info(_ context.Context, _ types.JID, preview bool, existing string) (*types.ProfilePictureInfo, error) {
	f.mu.Lock()
	f.calls++
	id, err, hook, call := f.id, f.err, f.hook, f.calls
	if !preview && f.full != "" {
		id = f.full
	}
	f.mu.Unlock()
	if hook != nil {
		hook(call)
	}
	switch {
	case err != nil:
		return nil, err
	case id == "":
		return nil, whatsmeow.ErrProfilePictureNotSet
	case id == existing:
		return nil, nil
	}
	return &types.ProfilePictureInfo{ID: id, URL: "https://x"}, nil
}

func (f *fotosFalsas) Get(context.Context, types.JID, *types.ProfilePictureInfo, int64) ([]byte, error) {
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil)
	return buf.Bytes(), err
}

func (f *fotosFalsas) set(id string, err error) {
	f.mu.Lock()
	f.id, f.err = id, err
	f.mu.Unlock()
}

func (f *fotosFalsas) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// ouvirEventos liga um cliente ao daemon e devolve os eventos dele.
func ouvirEventos(t *testing.T, d *Daemon) *ipc.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "ev.sock")
	srv, err := ipc.Listen(sock, d.handle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.srv = srv
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	cli, err := ipc.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	for i := 0; srv.Clients() == 0 && i < 200; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	return cli
}

// esperarEvento devolve o próximo evento do nome dado; nil se não vier no
// prazo. Os outros são descartados.
func esperarEvento(cli *ipc.Client, name string, wait time.Duration) *ipc.Frame {
	limit := time.After(wait)
	for {
		select {
		case f, ok := <-cli.Events():
			if !ok {
				return nil
			}
			if f.Event == name {
				return &f
			}
		case <-limit:
			return nil
		}
	}
}

const (
	anaJID = "5511900000001@s.whatsapp.net"
	calma  = 150 * time.Millisecond
)

func daemonComFotos(t *testing.T) (*Daemon, *fotosFalsas, *ipc.Client) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	d, _ := daemonPareado(t)
	src := &fotosFalsas{}
	d.avatars = newAvatars(src)
	d.avatars.limiter.Reset(time.Millisecond)
	cli := ouvirEventos(t, d)
	t.Cleanup(func() { esperarFotos(d) }) // por último: roda antes de apagar a pasta
	return d, src, cli
}

// esperarFotos espera as buscas em segundo plano, que gravam no cache do teste.
func esperarFotos(d *Daemon) {
	prazo := time.After(5 * time.Second)
	for {
		var f *avatarFetch
		d.avatars.mu.Lock()
		for _, f = range d.avatars.inflight {
			break
		}
		d.avatars.mu.Unlock()
		if f == nil {
			return
		}
		select {
		case <-f.done:
		case <-prazo:
			return
		}
	}
}

func jidsDe(t *testing.T, f *ipc.Frame) []string {
	t.Helper()
	if f == nil {
		t.Fatal("nenhum EvAvatar")
	}
	var c ipc.AvatarChange
	if err := json.Unmarshal(f.Data, &c); err != nil {
		t.Fatal(err)
	}
	return c.JIDs
}

func pedirFoto(t *testing.T, d *Daemon, jid string) *ipc.Media {
	t.Helper()
	md, err := d.avatar(context.Background(), jid)
	if err != nil {
		t.Fatalf("foto de %s: %v", jid, err)
	}
	return md
}

func TestFotoVencidaSaiNaHoraEAvisaSoSeMudou(t *testing.T) {
	d, src, cli := daemonComFotos(t)
	src.set("1", nil)
	primeira := pedirFoto(t, d, anaJID)
	if primeira == nil {
		t.Fatal("sem foto")
	}
	// Na validade: nada de rede.
	pedirFoto(t, d, anaJID)
	if src.n() != 1 {
		t.Fatalf("buscas dentro da validade: %d", src.n())
	}
	vencer := func(idade time.Duration) {
		meta, p := readAvatarMeta(anaJID)
		meta.Checked = time.Now().Add(-idade).Unix()
		if err := writeAvatarMeta(p, meta); err != nil {
			t.Fatal(err)
		}
	}
	vencer(5 * time.Hour)
	pedirFoto(t, d, anaJID)
	time.Sleep(calma)
	if src.n() != 1 {
		t.Fatal("5 h ainda vale")
	}
	// Vencida e igual: revalida sem avisar.
	vencer(7 * time.Hour)
	pedirFoto(t, d, anaJID)
	if f := esperarEvento(cli, ipc.EvAvatar, calma); f != nil {
		t.Fatalf("avisou sem mudança: %s", f.Data)
	}
	if meta, _ := readAvatarMeta(anaJID); src.n() != 2 || meta.stale(time.Now()) {
		t.Fatalf("não revalidou: %d %+v", src.n(), meta)
	}
	// Vencida e trocada: sai a antiga na hora, o aviso e depois a nova; o
	// arquivo antigo continua lá (o kitty pode estar usando).
	src.set("2", nil)
	vencer(7 * time.Hour)
	if md := pedirFoto(t, d, anaJID); md == nil || md.Path != primeira.Path {
		t.Fatalf("a antiga não saiu na hora: %+v", md)
	}
	if got := jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second)); !slices.Contains(got, anaJID) {
		t.Fatalf("JIDs: %v", got)
	}
	if md := pedirFoto(t, d, anaJID); md == nil || md.Path == primeira.Path {
		t.Fatalf("a nova não chegou: %+v", md)
	}
	if _, err := os.Stat(primeira.Path); err != nil {
		t.Fatal("apagou a foto antiga em uso")
	}
	// "Sem foto" também vence.
	src.set("", nil)
	vencer(7 * time.Hour)
	pedirFoto(t, d, anaJID)
	jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second))
	vencer(7 * time.Hour)
	src.set("3", nil)
	if md := pedirFoto(t, d, anaJID); md != nil {
		t.Fatalf("sem foto em cache: %+v", md)
	}
	jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second))
}

func TestFotoSemCacheComFalhaDevolveErro(t *testing.T) {
	d, src, _ := daemonComFotos(t)
	src.set("", errors.New("sem rede"))
	if md, err := d.avatar(context.Background(), anaJID); err == nil {
		t.Fatalf("a falha virou \"sem foto\": %+v", md)
	}
	// Escondida pela privacidade continua sendo "sem foto", sem erro.
	src.set("", whatsmeow.ErrProfilePictureUnauthorized)
	if md := pedirFoto(t, d, anaJID); md != nil {
		t.Fatalf("escondida: %+v", md)
	}
	if meta, _ := readAvatarMeta(anaJID); !meta.None {
		t.Fatalf("meta: %+v", meta)
	}
	// Com cache, a falha da revalidação não derruba o que há.
	src.set("", errors.New("sem rede"))
	meta, p := readAvatarMeta(anaJID)
	meta.Checked = 0
	_ = writeAvatarMeta(p, meta)
	pedirFoto(t, d, anaJID)
}

func TestEventoDeFoto(t *testing.T) {
	lid := types.NewJID("100000000000001", types.HiddenUserServer)
	ana, _ := types.ParseJID(anaJID)
	eu := types.NewJID("5511900000000", types.DefaultUserServer)
	meuLID := types.NewJID("200000000000002", types.HiddenUserServer)

	casos := []struct {
		nome   string
		evento types.JID
		key    string
		jids   []string
	}{
		{"pelo número", ana, anaJID, []string{anaJID, lid.String()}},
		{"pelo LID", lid, anaJID, []string{anaJID, lid.String()}},
		{"a sua, sem ID", eu, eu.String(), []string{eu.String(), meuLID.String()}},
		{"a sua, pelo LID", meuLID, eu.String(), []string{eu.String(), meuLID.String()}},
		{"grupo", types.NewJID("123", types.GroupServer), "123@g.us", []string{"123@g.us"}},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			d, src, cli := daemonComFotos(t)
			d.cli.Store.LID = types.NewADJID("200000000000002", 1, 7)
			if err := d.cli.Store.LIDs.PutLIDMapping(context.Background(), lid, ana); err != nil {
				t.Fatal(err)
			}
			src.set("1", nil)
			pedirFoto(t, d, c.key)
			src.set("2", nil)
			d.onEvent(&events.Picture{JID: c.evento}) // sem PictureID, como a sua
			if got := jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second)); !slices.Equal(got, c.jids) {
				t.Fatalf("JIDs %v, quer %v", got, c.jids)
			}
			// Pedida por qualquer dos nomes, é a mesma, sem outra busca.
			n := src.n()
			for _, j := range c.jids {
				md := pedirFoto(t, d, j)
				if md == nil || filepath.Base(md.Path) != safeName.ReplaceAllString(c.key, "_")+"_2.round.png" {
					t.Fatalf("%s: %+v", j, md)
				}
			}
			if src.n() != n {
				t.Fatal("cada nome tem o seu cache")
			}
			// Remove vale na hora, mesmo sem rede.
			src.set("2", errors.New("sem rede"))
			d.onEvent(&events.Picture{JID: c.evento, Remove: true})
			jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second))
			if md := pedirFoto(t, d, c.key); md != nil {
				t.Fatalf("foto removida continua: %+v", md)
			}
		})
	}
}

// Evento de uma foto que nunca foi buscada: avisa (a TUI pode estar nas
// iniciais por causa de uma falha), sem ir ao servidor por conta própria.
func TestEventoDeFotoSemCache(t *testing.T) {
	d, src, cli := daemonComFotos(t)
	ana, _ := types.ParseJID(anaJID)
	d.onEvent(&events.Picture{JID: ana, PictureID: "9"})
	jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second))
	if src.n() != 0 {
		t.Fatal("buscou foto que ninguém pediu")
	}
}

func TestInvalidacaoDuranteABuscaNaoSePerde(t *testing.T) {
	ana, _ := types.ParseJID(anaJID)
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove=%v", remove), func(t *testing.T) {
			d, src, _ := daemonComFotos(t)
			src.set("velha", nil)
			src.hook = func(call int) {
				if call == 1 { // a resposta já é "velha"; a troca chega agora
					if remove {
						src.set("", nil)
					} else {
						src.set("nova", nil)
					}
					d.onEvent(&events.Picture{JID: ana, Remove: remove})
				}
			}
			md := pedirFoto(t, d, anaJID)
			meta, _ := readAvatarMeta(anaJID)
			if remove {
				if md != nil || !meta.None {
					t.Fatalf("a foto removida voltou: %+v %+v", md, meta)
				}
				return
			}
			if meta.PicID != "nova" || meta.stale(time.Now()) {
				t.Fatalf("ficou com a velha: %+v", meta)
			}
		})
	}
}

// Uma busca por JID, por mais gente que peça.
func TestUmaBuscaPorJID(t *testing.T) {
	d, src, _ := daemonComFotos(t)
	src.set("1", nil)
	src.hook = func(int) { time.Sleep(50 * time.Millisecond) }
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if md, err := d.avatar(context.Background(), anaJID); err != nil || md == nil {
				t.Errorf("foto: %v %v", md, err)
			}
		}()
	}
	wg.Wait()
	if src.n() != 1 {
		t.Fatalf("buscas: %d", src.n())
	}
}

// A foto cheia com outro ID diz que a miniatura está velha; IDs que nunca
// batem não podem virar laço.
func TestFotoCheiaInvalidaAMiniaturaSemLaco(t *testing.T) {
	d, src, cli := daemonComFotos(t)
	ana, _ := types.ParseJID(anaJID)
	src.set("1", nil)
	pedirFoto(t, d, anaJID)
	src.set("2", nil)
	if md, err := d.fullPhoto(context.Background(), ana); err != nil || md == nil {
		t.Fatal(err)
	}
	jidsDe(t, esperarEvento(cli, ipc.EvAvatar, time.Second))

	src.full = "outro-id"
	antes := src.n()
	for range 5 {
		if _, err := d.fullPhoto(context.Background(), ana); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
	}
	// 5 cheias e uma única revalidação da miniatura.
	if got := src.n() - antes; got != 6 {
		t.Fatalf("buscas: %d, quer 6", got)
	}
	if f := esperarEvento(cli, ipc.EvAvatar, calma); f != nil {
		t.Fatal("avisou sem a miniatura mudar")
	}
}

func TestLimpezaDasFotos(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir, err := paths.AvatarDir()
	if err != nil {
		t.Fatal(err)
	}
	base := safeName.ReplaceAllString(anaJID, "_")
	velho := time.Now().Add(-8 * 24 * time.Hour)
	criar := func(name string, when time.Time) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, when, when)
	}
	ficam := []string{base + "_2.round.png", base + "_2.full.jpg", base + "_2.full.preview.png", "fallback-aabbcc-41.png"}
	for _, n := range ficam {
		criar(n, velho)
	}
	criar(base+"_1.round.png", time.Now()) // trocada agora há pouco
	saem := []string{base + "_0.round.png", base + "_0.full.jpg", base + "_0.full.preview.png", "resto.tmp"}
	for _, n := range saem {
		criar(n, velho)
	}
	_, meta := readAvatarMeta(anaJID)
	if err := writeAvatarMeta(meta, avatarMeta{PicID: "2", File: filepath.Join(dir, base+"_2.round.png")}); err != nil {
		t.Fatal(err)
	}
	n, err := pruneAvatars(time.Now())
	if err != nil || n != len(saem) {
		t.Fatalf("apagou %d: %v", n, err)
	}
	for _, f := range append(ficam, base+"_1.round.png", base+".json") {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("apagou %s", f)
		}
	}
}

func TestFotoDeCanal(t *testing.T) {
	md := &types.NewsletterMetadata{}
	if _, err := channelPicture(md, true, ""); !errors.Is(err, whatsmeow.ErrProfilePictureNotSet) {
		t.Fatalf("canal sem foto: %v", err)
	}
	md.ThreadMeta.Preview = types.ProfilePictureInfo{ID: "p", DirectPath: "/v/t61/p.jpg?ccb=1"}
	// Picture é ponteiro e pode faltar: a cheia cai na miniatura.
	if p, err := channelPicture(md, false, ""); err != nil || p.ID != "p" {
		t.Fatalf("sem Picture: %+v %v", p, err)
	}
	md.ThreadMeta.Picture = &types.ProfilePictureInfo{ID: "f", DirectPath: "/v/t61/f.jpg?ccb=1"}
	if p, _ := channelPicture(md, false, ""); p.ID != "f" {
		t.Fatalf("cheia: %+v", p)
	}
	if p, err := channelPicture(md, true, "p"); p != nil || err != nil {
		t.Fatalf("a mesma de antes: %+v %v", p, err)
	}
	// Endereço em que não dá para confiar: fica com as iniciais.
	for _, ruim := range []types.ProfilePictureInfo{
		{ID: "x"}, {ID: "x", DirectPath: "@mau.exemplo/a?b"}, {ID: "x", DirectPath: "/sem/assinatura.jpg"},
		{ID: "x", URL: "http://pps.whatsapp.net/a"}, {ID: "x", URL: "https://pps.whatsapp.net.mau.exemplo/a"},
		{ID: "x", URL: "https://127.0.0.1/a"}, {ID: "x", URL: "file:///etc/passwd"},
	} {
		m := &types.NewsletterMetadata{}
		m.ThreadMeta.Preview = ruim
		if p, err := channelPicture(m, true, ""); err == nil {
			t.Errorf("aceitou %+v: %+v", ruim, p)
		}
	}
	m := &types.NewsletterMetadata{}
	m.ThreadMeta.Preview = types.ProfilePictureInfo{ID: "x", URL: "https://pps.whatsapp.net/a?b"}
	if p, err := channelPicture(m, true, ""); err != nil || p.URL == "" {
		t.Fatalf("URL boa: %+v %v", p, err)
	}
}
