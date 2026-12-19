package wa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io/fs"
	"math"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// Largura máxima da prévia em pixels: a TUI mostra no máximo ~40 colunas,
// e o kitty reduz o resto. Prévia menor = menos disco e transmissão mais
// rápida para o terminal.
const previewMaxPx = 720

// Limite do cache de mídia; ao subir, o daemon apaga os mais antigos.
const mediaCacheMax = 500 << 20

var safeName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func mediaBase(id string) (string, error) {
	dir, err := paths.MediaDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, safeName.ReplaceAllString(id, "_")), nil
}

// cachedMedia devolve a mídia já baixada de uma mensagem, sem rede.
func cachedMedia(id string) *ipc.Media {
	base, err := mediaBase(id)
	if err != nil {
		return nil
	}
	matches, _ := filepath.Glob(base + ".*")
	if len(matches) == 0 {
		return nil
	}
	md := &ipc.Media{}
	for _, p := range matches {
		suffix := strings.TrimPrefix(p, base)
		switch {
		case strings.HasPrefix(suffix, ".audio."):
			md.AudioPath = p
		case strings.HasSuffix(p, ".preview.png"):
			md.Preview = p
		case strings.HasSuffix(p, ".thumb.png"):
			// miniatura embutida (thumbFor), não é a mídia baixada
		case strings.HasSuffix(p, ".anim"):
			// pasta dos quadros, lida abaixo
		default:
			md.Path = p
		}
	}
	if md.Path == "" {
		return nil
	}
	if md.Preview == "" {
		loadAnim(base, md)
	}
	if md.Preview != "" {
		md.Width, md.Height = pngSize(md.Preview)
	}
	return md
}

// downloadStickerAudio baixa e grava o áudio embutido de uma figurinha com
// som. Falha sem interromper o retorno da figurinha visual.
func (d *Daemon) downloadStickerAudio(ctx context.Context, id, base string, aud *waE2E.AudioMessage) string {
	data, err := d.cli.Download(ctx, aud)
	if err != nil {
		d.log.Warn("áudio da figurinha", "id", id, "err", err)
		return ""
	}
	audioPath := base + ".audio" + extFor(aud.GetMimetype(), "")
	if err := os.WriteFile(audioPath, data, 0o600); err != nil {
		d.log.Warn("áudio da figurinha", "id", id, "err", err)
		return ""
	}
	return audioPath
}

// downloadMedia baixa (ou pega do cache) a mídia de uma mensagem. Só
// funciona para mensagens com o protobuf original guardado.
func (d *Daemon) downloadMedia(ctx context.Context, chat, id string) (*ipc.Media, error) {
	if md := cachedMedia(id); md != nil {
		// Figurinha animada baixada antes de existir o decodificador: gera
		// os quadros agora a partir do arquivo em cache.
		if md.Preview == "" && strings.HasSuffix(md.Path, ".webp") {
			if data, err := os.ReadFile(md.Path); err == nil {
				d.animPreview(id, data, md)
			}
		}
		// Figurinha com áudio baixada antes deste recurso: busca só o áudio.
		if md.AudioPath == "" && strings.HasSuffix(md.Path, ".webp") {
			if _, raw, err := d.st.Message(chat, id); err == nil && len(raw) > 0 {
				var msg waE2E.Message
				if proto.Unmarshal(raw, &msg) == nil {
					if st := unwrapContent(&msg).GetStickerMessage(); st != nil && st.GetAudioMessage() != nil {
						if base, err := mediaBase(id); err == nil {
							md.AudioPath = d.downloadStickerAudio(ctx, id, base, st.GetAudioMessage())
						}
					}
				}
			}
		}
		return md, nil
	}
	_, raw, err := d.st.Message(chat, id)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("mídia de mensagem antiga (do pareamento) não pode ser baixada")
	}
	var msg waE2E.Message
	if err := proto.Unmarshal(raw, &msg); err != nil {
		return nil, err
	}
	u := unwrapContent(&msg)
	if u == nil {
		return nil, errors.New("essa mensagem não tem mídia")
	}

	var dl whatsmeow.DownloadableMessage
	var mimeType, fileName string
	isImage := false
	switch {
	case u.GetImageMessage() != nil:
		m := u.GetImageMessage()
		dl, mimeType, isImage = m, m.GetMimetype(), true
	case u.GetStickerMessage() != nil:
		m := u.GetStickerMessage()
		dl, mimeType, isImage = m, m.GetMimetype(), true
	case u.GetVideoMessage() != nil:
		m := u.GetVideoMessage()
		dl, mimeType = m, m.GetMimetype()
	case u.GetPtvMessage() != nil:
		m := u.GetPtvMessage()
		dl, mimeType = m, m.GetMimetype()
	case u.GetAudioMessage() != nil:
		m := u.GetAudioMessage()
		dl, mimeType = m, m.GetMimetype()
	case u.GetDocumentMessage() != nil:
		m := u.GetDocumentMessage()
		dl, mimeType, fileName = m, m.GetMimetype(), m.GetFileName()
	default:
		return nil, errors.New("essa mensagem não tem mídia")
	}

	data, err := d.cli.Download(ctx, dl)
	if err != nil {
		return nil, fmt.Errorf("baixando: %w", err)
	}
	base, err := mediaBase(id)
	if err != nil {
		return nil, err
	}
	md := &ipc.Media{Mime: mimeType, Path: base + extFor(mimeType, fileName)}
	if err := os.WriteFile(md.Path, data, 0o600); err != nil {
		return nil, err
	}
	if m, _, err := d.st.Message(chat, id); err == nil && m.Kind == "revoked" {
		d.dropMedia(chat, id) // apagada enquanto baixava
		return nil, errRevoked
	}
	if st := u.GetStickerMessage(); st != nil && st.GetAudioMessage() != nil {
		md.AudioPath = d.downloadStickerAudio(ctx, id, base, st.GetAudioMessage())
	}
	if v := u.GetVideoMessage(); v != nil && v.GetGifPlayback() {
		// GIF do WhatsApp é um MP4 curto: vira quadros para animar no kitty.
		if err := gifFrames(md.Path, base, md); err != nil {
			d.log.Warn("quadros do GIF", "id", id, "err", err)
		}
	}
	if isImage {
		md.Preview = base + ".preview.png"
		md.Width, md.Height, err = writePreview(data, md.Preview)
		if err != nil {
			md.Preview = ""
			os.Remove(base + ".preview.png")
			if !d.animPreview(id, data, md) {
				d.log.Warn("prévia da imagem", "id", id, "err", err)
			}
		}
	}
	return md, nil
}

type animManifest struct {
	Frames []string `json:"frames"`
	Delays []int    `json:"delays"`
}

// animPreview decodifica um webp animado e grava os quadros em
// <id>.anim/NNN.png com um manifesto de durações. Devolve false se o
// arquivo não for animado (ou não der para ler).
func (d *Daemon) animPreview(id string, data []byte, md *ipc.Media) bool {
	frames, err := decodeAnimatedWebP(data)
	if err != nil {
		return false
	}
	base, err := mediaBase(id)
	if err != nil {
		return false
	}
	dir := base + ".anim"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	var man animManifest
	for i, f := range frames {
		p := filepath.Join(dir, fmt.Sprintf("%03d.png", i))
		out, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return false
		}
		err = png.Encode(out, f.img)
		out.Close()
		if err != nil {
			return false
		}
		man.Frames = append(man.Frames, p)
		man.Delays = append(man.Delays, f.delay)
	}
	b, _ := json.Marshal(man)
	if os.WriteFile(filepath.Join(dir, "frames.json"), b, 0o600) != nil {
		return false
	}
	md.Frames, md.Delays = man.Frames, man.Delays
	md.Preview = man.Frames[0]
	md.Width, md.Height = pngSize(md.Preview)
	return true
}

// gifFrames extrai os quadros do MP4 de um GIF (10 por segundo, 320 px de
// largura, até 100) pelo GStreamer e grava como a animação das
// figurinhas, em <base>.anim.
func gifFrames(path, base string, md *ipc.Media) error {
	dir := base + ".anim"
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gst-launch-1.0", "-q",
		"filesrc", "location="+path, "!", "decodebin", "!", "videoconvert", "!", "videorate", "!",
		"video/x-raw,framerate=10/1", "!", "videoscale", "!", "video/x-raw,width=320,pixel-aspect-ratio=1/1", "!",
		"pngenc", "!", "multifilesink", "location="+filepath.Join(dir, "%03d.png"))
	if out, err := combinedOwned(cmd); err != nil {
		return fmt.Errorf("gst: %v %s", err, bytes.TrimSpace(out))
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.png"))
	sort.Strings(files)
	if len(files) == 0 {
		return errors.New("nenhum quadro")
	}
	for _, f := range files[min(len(files), 100):] {
		os.Remove(f)
	}
	files = files[:min(len(files), 100)]
	man := animManifest{Frames: files}
	for range files {
		man.Delays = append(man.Delays, 100)
	}
	b, _ := json.Marshal(man)
	if err := os.WriteFile(filepath.Join(dir, "frames.json"), b, 0o600); err != nil {
		return err
	}
	md.Frames, md.Delays, md.Preview = man.Frames, man.Delays, man.Frames[0]
	md.Width, md.Height = pngSize(md.Preview)
	return nil
}

// loadAnim completa md com os quadros já gravados, se houver.
func loadAnim(base string, md *ipc.Media) {
	b, err := os.ReadFile(filepath.Join(base+".anim", "frames.json"))
	if err != nil {
		return
	}
	var man animManifest
	if json.Unmarshal(b, &man) != nil || len(man.Frames) == 0 || len(man.Delays) != len(man.Frames) {
		return
	}
	// A limpeza do cache apaga arquivos soltos: quadro faltando invalida tudo.
	for _, f := range man.Frames {
		if _, err := os.Stat(f); err != nil {
			return
		}
	}
	md.Frames, md.Delays, md.Preview = man.Frames, man.Delays, man.Frames[0]
}

func extFor(mimeType, fileName string) string {
	if ext := filepath.Ext(fileName); ext != "" && len(ext) <= 6 && !strings.HasSuffix(ext, ".png") {
		return safeExt(ext)
	}
	mt, _, _ := strings.Cut(mimeType, ";")
	switch mt {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "audio/ogg":
		return ".ogg"
	case "video/mp4":
		return ".mp4"
	}
	if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
		return safeExt(exts[0])
	}
	return ".bin"
}

// safeExt evita colidir com o sufixo da prévia e com caracteres estranhos.
func safeExt(ext string) string {
	ext = "." + safeName.ReplaceAllString(strings.TrimPrefix(ext, "."), "")
	if ext == "." {
		return ".bin"
	}
	return ext
}

// writePreview decodifica a imagem (jpeg, png, gif, webp), reduz para no
// máximo previewMaxPx de largura e grava PNG, o formato que o kitty lê
// direto do arquivo.
func writePreview(data []byte, path string) (int, int, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > previewMaxPx {
		h = h * previewMaxPx / w
		w = previewMaxPx
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	if err := png.Encode(f, dst); err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

func pngSize(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// pruneMediaCache apaga os arquivos mais antigos até o cache caber no
// limite. Roda uma vez ao subir o daemon.
func pruneMediaCache() (removed int, err error) {
	dir, err := paths.MediaDir()
	if err != nil {
		return 0, err
	}
	type file struct {
		path string
		size int64
		mod  int64
	}
	var files []file
	var total int64
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return nil
		}
		files = append(files, file{p, info.Size(), info.ModTime().Unix()})
		total += info.Size()
		return nil
	})
	if err != nil || total <= mediaCacheMax {
		return 0, err
	}
	slices.SortFunc(files, func(a, b file) int { return int(a.mod - b.mod) })
	for _, f := range files {
		if total <= mediaCacheMax*8/10 {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
			removed++
		}
	}
	return removed, nil
}

// Lado maior da imagem enviada: o WhatsApp recomprime acima disso, e print
// de tela grande vira alguns MB à toa.
const (
	sendMaxPx   = 1600
	sendHDMaxPx = 4096
)

// sendOpts: como mandar a foto ou o vídeo (Request.Options).
type sendOpts struct {
	HD, Sticker, Once bool
	Assoc             *waE2E.MessageAssociation // item de álbum
}

// withAssoc liga a mensagem ao álbum, se for item de um.
func withAssoc(msg *waE2E.Message, o sendOpts) {
	if o.Assoc == nil {
		return
	}
	if msg.MessageContextInfo == nil {
		msg.MessageContextInfo = &waE2E.MessageContextInfo{}
	}
	msg.MessageContextInfo.MessageAssociation = o.Assoc
}

func parseSendOpts(opts []string) sendOpts {
	var o sendOpts
	for _, x := range opts {
		switch x {
		case "hd":
			o.HD = true
		case "sticker":
			o.Sticker = true
		case "once":
			o.Once = true
		}
	}
	return o
}

// sendImage envia um arquivo de imagem (o print colado na TUI) como foto,
// com legenda opcional. Converte para JPEG, que é o que o app espera.
func (d *Daemon) sendImage(ctx context.Context, chat, path, caption, replyTo string, o sendOpts) (any, error) {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return nil, fmt.Errorf("chat inválido: %w", err)
	}
	ci, quote, err := d.replyContext(chat, replyTo)
	if err != nil {
		return nil, err
	}
	im, full, err := d.prepareImage(ctx, path, caption, o.HD)
	if err != nil {
		return nil, err
	}
	im.ContextInfo = ci
	m := ipc.Message{Kind: "image", Text: tag("imagem", im.GetCaption()), Quote: quote}
	msg := &waE2E.Message{ImageMessage: im}
	if o.Once {
		// Visualização única: some do outro lado depois de aberta.
		im.ViewOnce = proto.Bool(true)
		msg = &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: msg}}
		return d.sendAndStore(ctx, jid, msg, ipc.Message{Kind: "other", Text: "[visualização única]", Quote: quote}, nil)
	}
	withAssoc(msg, o)
	return d.sendAndStore(ctx, jid, msg, m, func(id string) *ipc.Media {
		return cacheSentImage(id, full)
	})
}

// cacheSentImage põe a foto enviada no cache com o ID definitivo: aparece na
// hora, sem baixar.
func cacheSentImage(id string, full []byte) *ipc.Media {
	base, err := mediaBase(id)
	if err != nil {
		return nil
	}
	md := &ipc.Media{Mime: "image/jpeg", Path: base + ".jpg", Preview: base + ".preview.png"}
	if os.WriteFile(md.Path, full, 0o600) != nil {
		return nil
	}
	if md.Width, md.Height, err = writePreview(full, md.Preview); err != nil {
		md.Preview = ""
	}
	return md
}

// prepareImage lê a imagem, converte para JPEG (o que o app espera) e sobe;
// falta só mandar. Devolve também o JPEG enviado.
func (d *Daemon) prepareImage(ctx context.Context, path, caption string, hd bool) (*waE2E.ImageMessage, []byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("não é uma imagem: %w", err)
	}
	full, w, h := scaleJPEG(src, sendMaxPx, 85)
	if hd {
		full, w, h = scaleJPEG(src, sendHDMaxPx, 92) // HD: só reduz o que passa de 4096 px
	}
	thumb, _, _ := scaleJPEG(src, 72, 60)
	up, err := d.upload(ctx, full, whatsmeow.MediaImage)
	if err != nil {
		return nil, nil, fmt.Errorf("upload: %w", err)
	}
	im := &waE2E.ImageMessage{
		Mimetype:      proto.String("image/jpeg"),
		URL:           proto.String(up.URL),
		DirectPath:    proto.String(up.DirectPath),
		MediaKey:      up.MediaKey,
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    proto.Uint64(up.FileLength),
		Width:         proto.Uint32(uint32(w)),
		Height:        proto.Uint32(uint32(h)),
		JPEGThumbnail: thumb,
	}
	if caption = strings.TrimSpace(caption); caption != "" {
		im.Caption = proto.String(caption)
	}
	return im, full, nil
}

// prepareVideo sobe o MP4; falta só mandar.
func (d *Daemon) prepareVideo(ctx context.Context, path, caption string, data []byte) (*waE2E.VideoMessage, error) {
	up, err := d.upload(ctx, data, whatsmeow.MediaVideo)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	vm := &waE2E.VideoMessage{
		Mimetype: proto.String("video/mp4"), URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
		MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
		FileLength: proto.Uint64(up.FileLength), Seconds: proto.Uint32(uint32(mediaSeconds(ctx, path))),
	}
	if caption = strings.TrimSpace(caption); caption != "" {
		vm.Caption = proto.String(caption)
	}
	return vm, nil
}

// upload sobe um arquivo (ou usa o falso dos testes).
func (d *Daemon) upload(ctx context.Context, data []byte, kind whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	if d.uploadFn != nil {
		return d.uploadFn(ctx, data, kind)
	}
	return d.cli.Upload(ctx, data, kind)
}

func scaleJPEG(src image.Image, maxSide, quality int) ([]byte, int, int) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if s := max(w, h); s > maxSide {
		w, h = w*maxSide/s, h*maxSide/s
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	// Fundo branco: PNG com transparência viraria preto no JPEG.
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality})
	return buf.Bytes(), w, h
}

// recentStickers monta o seletor: figurinhas recentes sem repetir (mesmo
// arquivo = mesmo SHA-256), baixando as que ainda não estão no cache.
func (d *Daemon) recentStickers(ctx context.Context) ([]ipc.Sticker, error) {
	rows, err := d.st.RecentStickers(300)
	if err != nil {
		return nil, err
	}
	type cand struct{ chat, id string }
	seen := map[string]bool{}
	var cands []cand
	for _, r := range rows {
		var msg waE2E.Message
		if proto.Unmarshal(r[2].([]byte), &msg) != nil {
			continue
		}
		st := unwrapContent(&msg).GetStickerMessage()
		if st == nil {
			continue
		}
		key := string(st.GetFileSHA256())
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		cands = append(cands, cand{r[0].(string), r[1].(string)})
		if len(cands) == 48 {
			break
		}
	}

	// Baixa em paralelo (4 por vez); quem falhar (mídia expirada) fica de fora.
	out := make([]*ipc.Sticker, len(cands))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, c := range cands {
		wg.Add(1)
		d.goSafe("mídia: candidatos", func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			md, err := d.downloadMedia(ctx, c.chat, c.id)
			if err != nil || md.Preview == "" {
				return
			}
			out[i] = &ipc.Sticker{Chat: c.chat, ID: c.id, Preview: md.Preview, Width: md.Width, Height: md.Height,
				Frames: md.Frames, Delays: md.Delays}
		})
	}
	wg.Wait()
	list := []ipc.Sticker{}
	for _, st := range out {
		if st != nil {
			list = append(list, *st)
		}
	}
	return list, nil
}

// stickerSource pega bytes, prévia e metadados (tamanho, se é animada) de
// uma figurinha da biblioteca (srcChat == favoriteChat) ou de uma mensagem.
func (d *Daemon) stickerSource(ctx context.Context, srcChat, srcID string) (*ipc.Media, []byte, *waE2E.StickerMessage, error) {
	if srcChat == favoriteChat {
		md, data, err := d.downloadFavorite(ctx, srcID)
		if err != nil {
			return nil, nil, nil, err
		}
		f, err := d.st.Favorite(srcID)
		if err != nil {
			return nil, nil, nil, err
		}
		_, animErr := decodeAnimatedWebP(data)
		return md, data, &waE2E.StickerMessage{
			Width: proto.Uint32(uint32(f.Width)), Height: proto.Uint32(uint32(f.Height)),
			IsAnimated: proto.Bool(animErr == nil),
		}, nil
	}
	md, err := d.downloadMedia(ctx, srcChat, srcID)
	if err != nil {
		return nil, nil, nil, err
	}
	data, err := os.ReadFile(md.Path)
	if err != nil {
		return nil, nil, nil, err
	}
	_, raw, err := d.st.Message(srcChat, srcID)
	if err != nil {
		return nil, nil, nil, err
	}
	var orig waE2E.Message
	if err := proto.Unmarshal(raw, &orig); err != nil {
		return nil, nil, nil, errors.New("a mensagem de origem não é uma figurinha")
	}
	st := unwrapContent(&orig).GetStickerMessage()
	if st == nil {
		return nil, nil, nil, errors.New("a mensagem de origem não é uma figurinha")
	}
	return md, data, st, nil
}

// sendSticker reenvia uma figurinha já vista. Sobe o arquivo de novo em vez
// de reaproveitar URL e chave da mensagem original, que podem ter expirado.
func (d *Daemon) sendSticker(ctx context.Context, chat, srcChat, srcID, replyTo string) (any, error) {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return nil, fmt.Errorf("chat inválido: %w", err)
	}
	md, data, o, err := d.stickerSource(ctx, srcChat, srcID)
	if err != nil {
		return nil, err
	}

	up, err := d.upload(ctx, data, whatsmeow.MediaImage)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	ci, quote, err := d.replyContext(chat, replyTo)
	if err != nil {
		return nil, err
	}
	sm := &waE2E.StickerMessage{
		Mimetype:      proto.String("image/webp"),
		URL:           proto.String(up.URL),
		DirectPath:    proto.String(up.DirectPath),
		MediaKey:      up.MediaKey,
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    proto.Uint64(up.FileLength),
		Width:         proto.Uint32(o.GetWidth()),
		Height:        proto.Uint32(o.GetHeight()),
		IsAnimated:    proto.Bool(o.GetIsAnimated()),
		ContextInfo:   ci,
	}
	m := ipc.Message{Kind: "sticker", Text: "[figurinha]", Quote: quote}
	return d.sendAndStore(ctx, jid, &waE2E.Message{StickerMessage: sm}, m, func(id string) *ipc.Media {
		// Mesma prévia no cache com o ID novo: aparece no balão na hora.
		base, err := mediaBase(id)
		if err != nil {
			return nil
		}
		cp := &ipc.Media{Mime: "image/webp", Path: base + ".webp", Preview: base + ".preview.png", Width: md.Width, Height: md.Height}
		if os.WriteFile(cp.Path, data, 0o600) != nil {
			return nil
		}
		if pv, err := os.ReadFile(md.Preview); err == nil && os.WriteFile(cp.Preview, pv, 0o600) == nil {
			return cp
		}
		cp.Preview = ""
		return cp
	})
}

// thumbDisplayW é a largura "de mentira" da miniatura para a TUI: a
// imagem tem ~100px, mas deve ocupar o balão como a foto de verdade (o
// kitty amplia, borrada, como o app antes de baixar).
const thumbDisplayW = 360

// fillThumbs põe a miniatura embutida nas fotos e vídeos ainda não
// baixados. Gera <id>.thumb.png a partir do protobuf na primeira vez.
func (d *Daemon) fillThumbs(msgs []ipc.Message) {
	for i := range msgs {
		m := &msgs[i]
		if !m.HasRaw || (m.Kind != "image" && m.Kind != "video") {
			continue
		}
		if m.Media != nil && m.Media.Preview != "" {
			continue // já tem a prévia de verdade
		}
		m.Thumb = d.thumbFor(m.Chat, m.ID, isVideoNote(m.Text))
	}
}

// isVideoNote: recado de vídeo (PtvMessage), o vídeo redondo do app.
func isVideoNote(text string) bool { return strings.HasPrefix(text, "[recado de vídeo") }

func (d *Daemon) thumbFor(chat, id string, round bool) *ipc.Media {
	base, err := mediaBase(id)
	if err != nil {
		return nil
	}
	path := base + ".thumb.png"
	if round {
		// Nome próprio: as miniaturas quadradas antigas continuam no cache.
		path = base + ".round.png"
	}
	if _, err := os.Stat(path); err == nil {
		return pngThumb(path, nil, round)
	}
	_, raw, err := d.st.Message(chat, id)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var msg waE2E.Message
	if proto.Unmarshal(raw, &msg) != nil {
		return nil
	}
	jpg := msg.GetImageMessage().GetJPEGThumbnail()
	if v := msg.GetVideoMessage(); v != nil {
		jpg = v.GetJPEGThumbnail()
	} else if v := msg.GetPtvMessage(); v != nil {
		jpg = v.GetJPEGThumbnail()
	}
	return pngThumb(path, jpg, round)
}

// pngThumb grava a miniatura JPEG embutida como PNG em path (se ainda não
// existir) e devolve a mídia para a TUI. jpg nil: só lê o que já existe.
// round recorta em círculo (recado de vídeo).
func pngThumb(path string, jpg []byte, round bool) *ipc.Media {
	if _, err := os.Stat(path); err != nil {
		if len(jpg) == 0 {
			return nil
		}
		src, _, err := image.Decode(bytes.NewReader(jpg))
		if err != nil {
			return nil
		}
		if round {
			src = roundCrop(src)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return nil
		}
		err = png.Encode(f, src)
		f.Close()
		if err != nil {
			os.Remove(path)
			return nil
		}
	}
	w, h := pngSize(path)
	if w == 0 || h == 0 {
		return nil
	}
	return &ipc.Media{Preview: path, Width: thumbDisplayW, Height: thumbDisplayW * h / w}
}

// roundCrop corta o quadrado do centro e deixa só o círculo dele, com a
// borda suavizada e o resto transparente, como o recado de vídeo do app.
func roundCrop(src image.Image) *image.NRGBA {
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x0, y0 := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	out := image.NewNRGBA(image.Rect(0, 0, side, side))
	draw.Draw(out, out.Bounds(), src, image.Pt(x0, y0), draw.Src)
	r := float64(side) / 2
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			dx, dy := float64(x)+0.5-r, float64(y)+0.5-r
			// Cobertura do pixel: 1 dentro, 0 fora, rampa de 1 px na borda.
			a := r - math.Sqrt(dx*dx+dy*dy) + 0.5
			if a >= 1 {
				continue
			}
			i := out.PixOffset(x, y) + 3
			out.Pix[i] = uint8(float64(out.Pix[i]) * max(a, 0))
		}
	}
	return out
}
