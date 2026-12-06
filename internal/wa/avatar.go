package wa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"golang.org/x/image/draw"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// Fotos de perfil: a miniatura (preview) do WhatsApp, recortada em
// quadrado e guardada em ~/.cache/zapterm/avatars/. O que está em cache sai
// na hora; passado avatarTTL (ou depois de um aviso de troca), revalida em
// segundo plano e, se mudou, avisa as TUIs (ipc.EvAvatar). Foto escondida ou
// inexistente também fica em cache, para não perguntar a cada abertura.
const (
	avatarTTL       = 6 * time.Hour
	avatarPx        = 96
	avatarRate      = 300 * time.Millisecond // um pedido ao servidor por vez, espaçados
	avatarFetchTime = 2 * time.Minute        // prazo de uma busca, esperando a vez
	avatarKeep      = 7 * 24 * time.Hour     // foto trocada: some do disco depois disso
	avatarRefetches = 5                      // buscas seguidas enquanto a foto muda no meio
)

type avatarMeta struct {
	PicID   string `json:"pic_id,omitempty"`
	File    string `json:"file,omitempty"`
	None    bool   `json:"none,omitempty"`
	Checked int64  `json:"checked"` // unix s; 0 = vencida (revalidar)
}

// usable: dá para responder com o que está em cache. Arquivo do formato
// antigo (quadrado) ou apagado não vale.
func (meta avatarMeta) usable() bool {
	if meta.None {
		return true
	}
	if !strings.HasSuffix(meta.File, ".round.png") {
		return false
	}
	_, err := os.Stat(meta.File)
	return err == nil
}

func (meta avatarMeta) stale(now time.Time) bool {
	return now.Sub(time.Unix(meta.Checked, 0)) > avatarTTL
}

// same: é a mesma foto (ou a mesma falta de foto).
func (meta avatarMeta) same(o avatarMeta) bool {
	return meta.None == o.None && meta.PicID == o.PicID
}

// photoSource é de onde vêm as fotos: o WhatsApp, ou um falso nos testes.
type photoSource interface {
	// Info devolve a foto atual; nil sem erro = ainda é a existingID.
	Info(ctx context.Context, jid types.JID, preview bool, existingID string) (*types.ProfilePictureInfo, error)
	// Get baixa a imagem de info.
	Get(ctx context.Context, jid types.JID, info *types.ProfilePictureInfo, limit int64) ([]byte, error)
}

// avatarFetch é uma busca em andamento; quem chega depois espera a mesma.
type avatarFetch struct {
	done chan struct{}
	meta avatarMeta
	err  error
}

type avatars struct {
	mu       sync.Mutex // também protege a gravação dos meta
	inflight map[string]*avatarFetch
	gen      map[string]uint64 // sobe a cada aviso de troca: busca de antes não vale
	fullSeen map[string]string // último ID da foto cheia que divergiu do da miniatura
	limiter  *time.Ticker
	src      photoSource
}

func newAvatars(src photoSource) *avatars {
	return &avatars{
		inflight: map[string]*avatarFetch{},
		gen:      map[string]uint64{},
		fullSeen: map[string]string{},
		limiter:  time.NewTicker(avatarRate),
		src:      src,
	}
}

func avatarMetaPath(jid string) (string, error) {
	dir, err := paths.AvatarDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, safeName.ReplaceAllString(jid, "_")+".json"), nil
}

func readAvatarMeta(jid string) (avatarMeta, string) {
	var meta avatarMeta
	p, err := avatarMetaPath(jid)
	if err != nil {
		return meta, ""
	}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	return meta, p
}

func (meta avatarMeta) media() *ipc.Media {
	if meta.None || !meta.usable() {
		return nil
	}
	return &ipc.Media{Preview: meta.File, Path: meta.File, Width: avatarPx, Height: avatarPx}
}

// avatarJID é o JID pelo qual a foto fica guardada: sem aparelho e com o LID
// trocado pelo número. ok false: tipo que não tem foto.
func (d *Daemon) avatarJID(ctx context.Context, jid types.JID) (types.JID, bool) {
	if jid.IsEmpty() || jid.Server == types.BroadcastServer {
		return jid, false
	}
	return d.normalize(ctx, jid), true
}

// avatarJIDs são os nomes pelos quais a TUI pode conhecer a foto: o número e
// o LID, quando os dois são conhecidos.
func (d *Daemon) avatarJIDs(ctx context.Context, key types.JID) []string {
	out := []string{key.String()}
	if key.Server != types.DefaultUserServer {
		return out
	}
	if id := d.cli.Store.ID; id != nil && id.User == key.User && !d.cli.Store.LID.IsEmpty() {
		return append(out, d.cli.Store.LID.ToNonAD().String())
	}
	if lids := d.cli.Store.LIDs; lids != nil {
		if lid, err := lids.GetLIDForPN(ctx, key); err == nil && !lid.IsEmpty() {
			out = append(out, lid.ToNonAD().String())
		}
	}
	return out
}

func (d *Daemon) emitAvatar(ctx context.Context, key types.JID) {
	d.srv.Broadcast(ipc.EvAvatar, ipc.AvatarChange{JIDs: d.avatarJIDs(ctx, key)})
}

// avatar devolve a foto de perfil de um chat ou pessoa (nil = sem foto). Com
// cache, responde na hora e revalida em segundo plano se venceu; sem cache,
// espera a busca, e a falha dela volta como erro (a TUI tenta de novo).
func (d *Daemon) avatar(ctx context.Context, chat string) (*ipc.Media, error) {
	parsed, err := types.ParseJID(chat)
	if err != nil {
		return nil, err
	}
	jid, ok := d.avatarJID(ctx, parsed)
	if !ok {
		return nil, nil
	}
	if meta, _ := readAvatarMeta(jid.String()); meta.usable() {
		if meta.stale(time.Now()) {
			d.startAvatarFetch(jid)
		}
		return meta.media(), nil
	}
	f := d.startAvatarFetch(jid)
	select {
	case <-f.done:
		return f.meta.media(), f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// startAvatarFetch busca a foto em segundo plano, uma busca por JID de cada
// vez: quem chega durante uma recebe a mesma.
func (d *Daemon) startAvatarFetch(jid types.JID) *avatarFetch {
	av, key := d.avatars, jid.String()
	av.mu.Lock()
	defer av.mu.Unlock()
	if f := av.inflight[key]; f != nil {
		return f
	}
	f := &avatarFetch{done: make(chan struct{})}
	av.inflight[key] = f
	d.goSafe("foto de perfil", func() { d.runAvatarFetch(jid, f) })
	return f
}

func (d *Daemon) runAvatarFetch(jid types.JID, f *avatarFetch) {
	av, key := d.avatars, jid.String()
	ctx, cancel := context.WithTimeout(context.Background(), avatarFetchTime)
	defer cancel()
	changed := false
	defer func() {
		if r := recover(); r != nil { // ex.: a sessão saiu no meio
			f.err = fmt.Errorf("foto de perfil: %v", r)
			av.mu.Lock()
			delete(av.inflight, key)
			av.mu.Unlock()
		}
		if f.err != nil {
			d.log.Warn("foto de perfil", "jid", key, "err", f.err)
		}
		close(f.done)
		if changed {
			d.emitAvatar(context.Background(), jid)
		}
	}()
	for try := 1; ; try++ {
		av.mu.Lock()
		gen := av.gen[key]
		av.mu.Unlock()
		old, _ := readAvatarMeta(key)

		var meta avatarMeta
		var err error
		select {
		case <-av.limiter.C:
			meta, err = d.fetchAvatar(ctx, jid, old)
		case <-ctx.Done():
			err = ctx.Err()
		}

		av.mu.Lock()
		if av.gen[key] != gen && try < avatarRefetches && ctx.Err() == nil {
			av.mu.Unlock()
			continue // trocaram a foto durante a busca: esta já nasceu velha
		}
		cur, path := readAvatarMeta(key)
		if err == nil {
			if av.gen[key] != gen {
				meta.Checked = 0 // continua mudando: fica vencida
			}
			if err = writeAvatarMeta(path, meta); err == nil {
				// Primeira foto deste JID: quem pediu recebe na resposta.
				changed = (cur != avatarMeta{}) && !cur.same(meta)
				if cur.File != "" && cur.File != meta.File {
					now := time.Now() // os avatarKeep de vida contam da troca
					_ = os.Chtimes(cur.File, now, now)
				}
			}
		}
		f.meta, f.err = meta, err
		delete(av.inflight, key)
		av.mu.Unlock()
		return
	}
}

// onPicture: alguém (ou um grupo, ou você) trocou ou tirou a foto. A sua
// própria foto chega sem PictureID, então vale só "mudou".
func (d *Daemon) onPicture(ctx context.Context, e *events.Picture) {
	if jid, ok := d.avatarJID(ctx, e.JID); ok {
		d.invalidateAvatar(ctx, jid, e.Remove)
	}
}

// invalidateAvatar marca a foto como vencida, mantendo a imagem antiga até a
// nova chegar, e manda buscar. removed: já se sabe que não há mais foto.
func (d *Daemon) invalidateAvatar(ctx context.Context, jid types.JID, removed bool) {
	av, key := d.avatars, jid.String()
	av.mu.Lock()
	av.gen[key]++
	meta, path := readAvatarMeta(key)
	known := meta != avatarMeta{}
	emit := !known // a TUI pode estar com as iniciais de um pedido que falhou
	switch {
	case removed:
		emit = emit || !meta.None
		if meta.File != "" {
			now := time.Now()
			_ = os.Chtimes(meta.File, now, now)
		}
		meta = avatarMeta{None: true, Checked: time.Now().Unix()}
	default:
		meta.Checked = 0
	}
	if known || removed {
		if err := writeAvatarMeta(path, meta); err != nil {
			d.log.Warn("foto de perfil", "jid", key, "err", err)
		}
	}
	av.mu.Unlock()
	if emit {
		d.emitAvatar(ctx, jid)
	}
	if known && !removed {
		d.startAvatarFetch(jid)
	}
}

// forgetAvatar: a foto do chat mudou por aqui.
func (d *Daemon) forgetAvatar(ctx context.Context, jid types.JID, removed bool) {
	jid, ok := d.avatarJID(ctx, jid)
	if !ok {
		return
	}
	d.invalidateAvatar(ctx, jid, removed)
	d.emitAvatar(ctx, jid)
}

// noteFullPhoto compara a foto cheia que acabou de vir com a miniatura em
// cache: IDs diferentes = a miniatura está velha. Para algumas contas os dois
// IDs nunca batem; por isso cada ID cheio só invalida uma vez.
func (d *Daemon) noteFullPhoto(ctx context.Context, jid types.JID, id string) {
	jid, ok := d.avatarJID(ctx, jid)
	if !ok {
		return
	}
	meta, _ := readAvatarMeta(jid.String())
	if meta == (avatarMeta{}) || meta.PicID == id {
		return
	}
	av := d.avatars
	av.mu.Lock()
	seen, dup := av.fullSeen[jid.String()]
	av.fullSeen[jid.String()] = id
	av.mu.Unlock()
	if dup && seen == id {
		return
	}
	d.invalidateAvatar(ctx, jid, false)
}

// fetchAvatar busca a foto no servidor e grava a imagem; o meta quem grava é
// runAvatarFetch, depois de conferir se a foto não mudou no meio.
func (d *Daemon) fetchAvatar(ctx context.Context, jid types.JID, old avatarMeta) (avatarMeta, error) {
	meta := avatarMeta{Checked: time.Now().Unix()}
	existing := ""
	if old.usable() {
		existing = old.PicID
	}
	info, err := d.avatars.src.Info(ctx, jid, true, existing)
	switch {
	case errors.Is(err, whatsmeow.ErrProfilePictureNotSet), errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
		meta.None = true
		return meta, nil
	case err != nil:
		return old, err
	case info == nil:
		// Mesma foto de antes (ExistingID bateu): só renova a validade.
		old.Checked = meta.Checked
		return old, nil
	}

	dir, err := paths.AvatarDir()
	if err != nil {
		return old, err
	}
	// O ID da foto vai no nome: foto nova = arquivo novo, e o kitty não
	// reaproveita a imagem antiga que já tem na memória.
	file := filepath.Join(dir, fmt.Sprintf("%s_%s.round.png",
		safeName.ReplaceAllString(jid.String(), "_"), safeName.ReplaceAllString(info.ID, "_")))
	data, err := d.avatars.src.Get(ctx, jid, info, 5<<20)
	if err != nil {
		return old, err
	}
	if err := writeRoundAvatar(data, file); err != nil {
		return old, err
	}
	meta.PicID, meta.File = info.ID, file
	return meta, nil
}

// writeRoundAvatar recorta a foto em círculo e grava o PNG de avatarPx.
func writeRoundAvatar(data []byte, file string) error {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	// Recorte quadrado central, reduzido para avatarPx.
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2, 0, 0)
	crop.Max = crop.Min.Add(image.Pt(side, side))
	sq := image.NewRGBA(image.Rect(0, 0, avatarPx, avatarPx))
	draw.CatmullRom.Scale(sq, sq.Bounds(), src, crop, draw.Src, nil)
	// Recorte redondo como no app: cantos transparentes deixam aparecer o
	// fundo da TUI.
	dst := image.NewRGBA(sq.Bounds())
	draw.DrawMask(dst, dst.Bounds(), sq, image.Point{}, roundMask(avatarPx), image.Point{}, draw.Over)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return err
	}
	return paths.WriteAtomic(file, buf.Bytes())
}

// waPhotos busca as fotos no WhatsApp: pessoas e grupos pela consulta de foto
// de perfil, canais pelos dados do canal.
type waPhotos struct{ d *Daemon }

func (w waPhotos) Info(ctx context.Context, jid types.JID, preview bool, existingID string) (*types.ProfilePictureInfo, error) {
	if !w.d.paired() {
		return nil, errors.New("não conectado")
	}
	if jid.Server == types.NewsletterServer {
		md, err := w.d.cli.GetNewsletterInfo(ctx, jid)
		if err != nil {
			return nil, err
		}
		return channelPicture(md, preview, existingID)
	}
	return w.d.cli.GetProfilePictureInfo(ctx, jid, &whatsmeow.GetProfilePictureParams{
		Preview: preview, ExistingID: existingID})
}

func (w waPhotos) Get(ctx context.Context, jid types.JID, info *types.ProfilePictureInfo, limit int64) ([]byte, error) {
	if jid.Server == types.NewsletterServer && info.URL == "" {
		// O whatsmeow monta o endereço nos servidores de mídia da sessão.
		data, err := w.d.cli.DownloadMediaWithOnlyPath(ctx, info.DirectPath)
		if err == nil && int64(len(data)) > limit {
			err = errors.New("foto grande demais")
		}
		return data, err
	}
	return httpGet(ctx, info.URL, limit)
}

// channelPicture escolhe a foto do canal: a miniatura (Preview) ou a cheia
// (Picture, que pode faltar), uma no lugar da outra. Só vale com ID e com um
// endereço em que dá para confiar: caminho absoluto com a assinatura na query
// (o host quem escolhe é o whatsmeow) ou HTTPS nos domínios do WhatsApp.
func channelPicture(md *types.NewsletterMetadata, preview bool, existingID string) (*types.ProfilePictureInfo, error) {
	if md == nil {
		return nil, whatsmeow.ErrProfilePictureNotSet
	}
	var full types.ProfilePictureInfo
	if p := md.ThreadMeta.Picture; p != nil {
		full = *p
	}
	order := []types.ProfilePictureInfo{full, md.ThreadMeta.Preview}
	if preview {
		order[0], order[1] = order[1], order[0]
	}
	for _, p := range order {
		if p.ID == "" {
			continue
		}
		if !safePhotoURL(p.URL) {
			p.URL = ""
		}
		if p.URL == "" && (!strings.HasPrefix(p.DirectPath, "/") || !strings.Contains(p.DirectPath, "?")) {
			continue
		}
		if p.ID == existingID {
			return nil, nil
		}
		return &p, nil
	}
	return nil, whatsmeow.ErrProfilePictureNotSet
}

// safePhotoURL: HTTPS, sem usuário nem porta, num domínio do WhatsApp.
func safePhotoURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	return strings.HasSuffix(u.Hostname(), ".whatsapp.net")
}

var avatarHTTP = &http.Client{Timeout: 20 * time.Second}

func httpGet(ctx context.Context, addr string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := avatarHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func writeAvatarMeta(path string, meta avatarMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return paths.WriteAtomic(path, b)
}

// pruneAvatars apaga do cache as fotos trocadas há mais de avatarKeep. Ficam
// as citadas por um meta válido, a cheia da foto atual e as iniciais
// (fallback-*), que a TUI gera.
func pruneAvatars(now time.Time) (int, error) {
	dir, err := paths.AvatarDir()
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	keep := map[string]bool{}
	for _, e := range entries {
		base, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var meta avatarMeta
		if err != nil || json.Unmarshal(b, &meta) != nil || meta.File == "" {
			continue
		}
		keep[filepath.Base(meta.File)] = true
		full := base + "_" + safeName.ReplaceAllString(meta.PicID, "_") + ".full"
		keep[full+".jpg"], keep[full+".preview.png"] = true, true
	}
	n := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || keep[name] || strings.HasSuffix(name, ".json") || strings.HasPrefix(name, "fallback-") {
			continue
		}
		if info, err := e.Info(); err != nil || now.Sub(info.ModTime()) <= avatarKeep {
			continue
		}
		if os.Remove(filepath.Join(dir, name)) == nil {
			n++
		}
	}
	return n, nil
}

// roundMask é um círculo opaco com borda suavizada em 1px.
func roundMask(px int) *image.Alpha {
	m := image.NewAlpha(image.Rect(0, 0, px, px))
	r := float64(px) / 2
	inner := (r - 1) * (r - 1)
	for y := 0; y < px; y++ {
		for x := 0; x < px; x++ {
			dx, dy := float64(x)+0.5-r, float64(y)+0.5-r
			d2 := dx*dx + dy*dy
			switch {
			case d2 <= inner:
				m.SetAlpha(x, y, color.Alpha{255})
			case d2 < r*r:
				m.SetAlpha(x, y, color.Alpha{uint8(255 * (r*r - d2) / (r*r - inner))})
			}
		}
	}
	return m
}
