package tui

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Imagens no kitty com "Unicode placeholders": a imagem é transmitida uma
// vez (o kitty lê o PNG direto do arquivo) e depois desenhada como texto,
// um caractere especial por célula, colorido com o id da imagem. Por ser
// texto, ela rola com o viewport, respeita as bordas e convive com o
// renderer do Bubble Tea, que não sabe nada de gráficos.
//
// https://sw.kovidgoyal.net/kitty/graphics-protocol/#unicode-placeholders

// Tamanho presumido da célula em pixels (kitty, fonte ~11pt). Só serve para
// escolher quantas colunas e linhas a imagem ocupa; o kitty encaixa a
// imagem nesse retângulo mantendo a proporção.
const cellW, cellH = 9, 19

// kittyBudget é quanto a TUI deixa ocupar no kitty, em bytes de imagem
// decodificada (RGBA). O kitty tem o limite dele (320 MB por padrão) e, ao
// passar, descarta as imagens mais antigas sem avisar: sem este teto, as
// fotos de perfil (as primeiras transmitidas) sumiam e a TUI não as mandava de
// novo. Bem abaixo do limite, de propósito.
const kittyBudget = 128 << 20

type kimage struct {
	id         uint32
	cols, rows int
	cost       int    // bytes estimados no kitty: pixels × 4 × quadros
	used       uint64 // im.tick do último quadro que a usou
}

type images struct {
	enabled bool
	next    uint32
	placed  map[string]*kimage // chave: caminho + tamanho
	pending []string           // comandos de transmissão ainda não enviados
	tick    uint64             // sobe uma vez por Update (frame)
	bytes   int                // soma do custo das imagens em placed
	// lastRefocus é quando a última retransmissão por foco aconteceu.
	lastRefocus time.Time
}

// refocusEvery: intervalo mínimo entre retransmissões por foco. Cada uma
// reenvia todas as imagens da tela (o kitty relê os arquivos), então não se
// faz a cada troca de janela.
const refocusEvery = 30 * time.Second

// refocus: a janela da TUI ganhou foco de novo. Outra coisa pode ter limpado
// as imagens do kitty (um `clear`, outra janela, um reset do terminal); reenviar
// tudo resolve. No máximo uma vez a cada refocusEvery.
func (im *images) refocus(now time.Time) {
	if len(im.placed) == 0 || now.Sub(im.lastRefocus) < refocusEvery {
		return
	}
	im.lastRefocus = now
	im.reset()
}

// frame marca o começo de um quadro novo. Chamado uma vez por Update.
func (im *images) frame() { im.tick++ }

// GraphicsTerminal: o terminal onde isto roda desenha imagens (protocolo
// gráfico do kitty). O doctor usa a mesma detecção da TUI.
func GraphicsTerminal() bool {
	return graphicsTerminal(os.Getenv)
}

func graphicsTerminal(getenv func(string) string) bool {
	// Dentro de tmux/screen sem passthrough, sequências gráficas viram lixo.
	// O usuário ainda pode forçar com ZAPTERM_IMAGES=1.
	if getenv("TMUX") != "" || getenv("STY") != "" {
		return false
	}
	term := getenv("TERM")
	termProg := getenv("TERM_PROGRAM")
	switch {
	case term == "xterm-kitty" || getenv("KITTY_WINDOW_ID") != "":
		return true
	case term == "xterm-ghostty" || strings.EqualFold(termProg, "ghostty") || getenv("GHOSTTY_RESOURCES_DIR") != "":
		return true
	case strings.EqualFold(termProg, "WezTerm") || getenv("WEZTERM_EXECUTABLE") != "" || getenv("WEZTERM_PANE") != "":
		return true
	case getenv("KONSOLE_VERSION") != "":
		return true
	}
	return false
}

func newImages() *images {
	on := GraphicsTerminal() && imagesAllowed()
	if os.Getenv("ZAPTERM_IMAGES") == "1" {
		on = true // força, para testes fora do kitty
	}
	return &images{enabled: on, next: 1, placed: map[string]*kimage{}}
}

// block devolve a imagem como bloco de texto de até maxCols×maxRows
// células, ou "" se não houver suporte. A transmissão fica pendente até
// flush().
func (im *images) block(path string, pxW, pxH, maxCols, maxRows int) string {
	return im.place(path, nil, nil, pxW, pxH, maxCols, maxRows)
}

// media desenha a mídia de uma mensagem: animada (figurinha) se tiver
// quadros, senão a prévia estática.
func (im *images) media(md *ipc.Media, maxCols, maxRows int) string {
	if md == nil || md.Preview == "" {
		return ""
	}
	if len(md.Frames) > 1 && len(md.Delays) == len(md.Frames) {
		return im.place(md.Frames[0], md.Frames[1:], md.Delays, md.Width, md.Height, maxCols, maxRows)
	}
	return im.block(md.Preview, md.Width, md.Height, maxCols, maxRows)
}

// place transmite a imagem (e, se houver, os quadros da animação) e devolve
// os placeholders. Animação no kitty: o primeiro quadro vem no a=T, os
// outros em a=f com a duração em z, o r=1 recebe a duração do primeiro e
// s=3,v=1 põe para rodar em loop. O kitty anima sozinho; a TUI não
// redesenha nada.
func (im *images) place(path string, frames []string, delays []int, pxW, pxH, maxCols, maxRows int) string {
	if !im.enabled || path == "" || pxW <= 0 || pxH <= 0 || maxCols < 2 || maxRows < 1 {
		return ""
	}
	cols := min(maxCols, (pxW+cellW-1)/cellW)
	rows := max(1, (cols*cellW*pxH/pxW+cellH/2)/cellH)
	if rows > maxRows { // foto em pé muito alta: limita a altura
		rows = maxRows
		cols = max(2, min(cols, (rows*cellH*pxW/pxH)/cellW))
	}
	key := fmt.Sprintf("%s|%dx%d", path, cols, rows)
	if k := im.placed[key]; k != nil {
		k.used = im.tick
		return placeholder(k)
	}
	k := &kimage{id: im.next, cols: cols, rows: rows, used: im.tick,
		cost: pxW * pxH * 4 * (1 + len(frames))}
	im.next++
	im.placed[key] = k
	im.bytes += k.cost
	im.pending = append(im.pending, fmt.Sprintf("\x1b_Ga=T,U=1,f=100,t=f,i=%d,c=%d,r=%d,q=2;%s\x1b\\",
		k.id, cols, rows, base64.StdEncoding.EncodeToString([]byte(path))))
	if len(frames) > 0 {
		for i, f := range frames {
			im.pending = append(im.pending, fmt.Sprintf("\x1b_Ga=f,i=%d,f=100,t=f,z=%d,q=2;%s\x1b\\",
				k.id, delays[i+1], base64.StdEncoding.EncodeToString([]byte(f))))
		}
		im.pending = append(im.pending,
			fmt.Sprintf("\x1b_Ga=a,i=%d,r=1,z=%d,q=2\x1b\\", k.id, delays[0]),
			fmt.Sprintf("\x1b_Ga=a,i=%d,s=3,v=1,q=2\x1b\\", k.id))
	}
	im.evict()
	return placeholder(k)
}

// evict apaga do kitty, pelo id, as imagens menos usadas até a soma voltar ao
// teto. Uma imagem usada neste quadro (used == tick) nunca sai: se só elas
// couberem acima do teto, fica acima mesmo. Quem foi apagado é retransmitido
// na próxima vez que place o pedir (a chave some de placed).
func (im *images) evict() {
	for im.bytes > kittyBudget {
		var victim string
		var vk *kimage
		for key, k := range im.placed {
			if k.used == im.tick {
				continue
			}
			if vk == nil || k.used < vk.used || (k.used == vk.used && k.id < vk.id) {
				victim, vk = key, k
			}
		}
		if vk == nil {
			return
		}
		im.pending = append(im.pending, fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", vk.id))
		im.bytes -= vk.cost
		delete(im.placed, victim)
	}
}

func placeholder(k *kimage) string {
	// O id vai na cor do texto (24 bits).
	fg := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (k.id>>16)&0xff, (k.id>>8)&0xff, k.id&0xff)
	var b strings.Builder
	for r := 0; r < k.rows; r++ {
		if r > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(fg)
		for c := 0; c < k.cols; c++ {
			b.WriteRune(kitty.Placeholder)
			b.WriteRune(kitty.Diacritic(r))
			b.WriteRune(kitty.Diacritic(c))
		}
		b.WriteString("\x1b[39m")
	}
	return b.String()
}

// reset esquece as imagens já transmitidas, para o próximo quadro mandar
// tudo de novo. Necessário no redimensionamento: o kitty descarta as
// imagens transmitidas antes dele, e os placeholders ficariam vazios.
func (im *images) reset() {
	if !im.enabled || len(im.placed) == 0 {
		return
	}
	var b strings.Builder
	for _, k := range im.placed {
		fmt.Fprintf(&b, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", k.id)
	}
	im.pending = append([]string{b.String()}, im.pending...)
	im.placed = map[string]*kimage{}
	im.bytes = 0
}

// flush manda ao terminal as transmissões pendentes.
func (im *images) flush() tea.Cmd {
	if len(im.pending) == 0 {
		return nil
	}
	seq := strings.Join(im.pending, "")
	im.pending = nil
	return tea.Raw(seq)
}

// cleanup apaga do kitty as imagens desta sessão; roda depois que a TUI
// sai, com o terminal já fora do modo alternativo.
func (im *images) cleanup() {
	if !im.enabled {
		return
	}
	var b strings.Builder
	for _, k := range im.placed {
		fmt.Fprintf(&b, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", k.id)
	}
	os.Stdout.WriteString(b.String())
}

// openExternal abre um arquivo fora da TUI, desligado do terminal. Não usa
// o xdg-open de cara porque no sistema dele imagem, vídeo e PDF caem no
// navegador: escolhe um programa por tipo, o primeiro instalado da lista,
// e só então cai no xdg-open.
func openExternal(path string) error {
	name, args := opener(path, exec.LookPath)
	if c := configuredApp(fileKind(path), path); c != nil {
		name, args = c[0], c[1:] // [apps] no config manda
	}
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

var (
	videoExts = map[string]bool{".mp4": true, ".webm": true, ".mkv": true, ".3gp": true, ".mov": true, ".m4v": true}
	imageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true}

	videoPlayers = []string{"mpv", "vlc", "celluloid", "haruna"}
	pdfViewers   = []string{"zathura", "sioyek", "mupdf", "evince", "papers", "okular"}
	imageViewers = []string{"imv", "swayimg", "feh"}
)

// opener decide programa e argumentos para um arquivo. lookPath é
// parâmetro para os testes não dependerem do que está instalado.
func opener(path string, lookPath func(string) (string, error)) (string, []string) {
	first := func(list []string) string {
		for _, p := range list {
			if _, err := lookPath(p); err == nil {
				return p
			}
		}
		return ""
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case ext == ".pdf":
		if p := first(pdfViewers); p != "" {
			return p, []string{path}
		}
	case videoExts[ext]:
		if p := first(videoPlayers); p != "" {
			return p, []string{path}
		}
		// Sem player: o GStreamer abre o vídeo numa janela simples do
		// Wayland (sem controles; fecha quando acaba).
		if _, err := lookPath("gst-launch-1.0"); err == nil {
			u := url.URL{Scheme: "file", Path: path}
			return "gst-launch-1.0", []string{"-q", "playbin", "uri=" + u.String()}
		}
	case imageExts[ext]:
		if p := first(imageViewers); p != "" {
			return p, []string{path}
		}
	}
	return "xdg-open", []string{path}
}

// openURL abre um link no navegador padrão (aqui o xdg-open é o certo).
func openURL(u string) error {
	args := configuredApp("browser", u)
	if args == nil {
		args = []string{"xdg-open", u}
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

// fileKind classifica o arquivo para [apps] do config.
func fileKind(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case ext == ".pdf":
		return "pdf"
	case videoExts[ext]:
		return "video"
	case imageExts[ext]:
		return "image"
	}
	return ""
}
