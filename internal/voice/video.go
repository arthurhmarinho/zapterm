package voice

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

const (
	// maxAUBytes limita uma Access Unit Annex-B para nunca crescer sem limite.
	maxAUBytes = 1 << 20 // 1 MiB
	// maxPNGBytes limita um quadro PNG extraído do stream do decoder.
	maxPNGBytes = 4 << 20 // 4 MiB
	// videoQueueLen mantém fila curta para não travar a goroutine RTP da meowcaller.
	videoQueueLen = 4
)

var (
	errVideoClosed = errors.New("vídeo já encerrado")
	pngSignature   = []byte("\x89PNG\r\n\x1a\n")
	pngIEND        = []byte("IEND")
	pngIHDR        = []byte("IHDR")

	// hasGstPlugin verifica se um elemento GStreamer está instalado.
	// Substituível em testes sem precisar do gst-inspect-1.0.
	hasGstPlugin = gstInspectExists

	codecCacheMu    sync.Mutex
	codecCacheReady bool
	cachedEnc       string
	cachedDec       string
)

func gstInspectExists(name string) bool {
	if _, err := exec.LookPath("gst-inspect-1.0"); err != nil {
		return false
	}
	return exec.Command("gst-inspect-1.0", name).Run() == nil
}

// resetCodecCache limpa o cache de detecção de codecs (uso em testes).
func resetCodecCache() {
	codecCacheMu.Lock()
	defer codecCacheMu.Unlock()
	codecCacheReady = false
	cachedEnc = ""
	cachedDec = ""
}

// DetectVideoEncoder devolve o melhor encoder H.264 instalado ("openh264enc" ou "x264enc").
func DetectVideoEncoder() string {
	enc, _ := VideoAvailable()
	return enc
}

// DetectVideoDecoder devolve o melhor decoder H.264 instalado ("openh264dec" ou "avdec_h264").
func DetectVideoDecoder() string {
	_, dec := VideoAvailable()
	return dec
}

// VideoAvailable devolve os nomes dos codecs H.264 disponíveis para chamadas de vídeo.
func VideoAvailable() (enc, dec string) {
	codecCacheMu.Lock()
	defer codecCacheMu.Unlock()
	if codecCacheReady {
		return cachedEnc, cachedDec
	}
	switch {
	case hasGstPlugin("openh264enc"):
		cachedEnc = "openh264enc"
	case hasGstPlugin("x264enc"):
		cachedEnc = "x264enc"
	}
	switch {
	case hasGstPlugin("openh264dec"):
		cachedDec = "openh264dec"
	case hasGstPlugin("avdec_h264"):
		cachedDec = "avdec_h264"
	}
	codecCacheReady = true
	return cachedEnc, cachedDec
}

// CameraArgv monta o comando gst-launch-1.0 para capturar da webcam e emitir
// Access Units H.264 Annex-B no stdout.
func CameraArgv(enc string) []string {
	argv := []string{
		"gst-launch-1.0", "-q",
		"v4l2src",
		"!", "videoconvert",
		"!", "videoscale",
		"!", "video/x-raw,width=640,height=360,framerate=15/1",
		"!", enc,
	}
	switch enc {
	case "openh264enc":
		argv = append(argv, "complexity=low", "bitrate=600000", "gop-size=30")
	case "x264enc":
		argv = append(argv, "tune=zerolatency", "speed-preset=ultrafast", "bitrate=600", "key-int-max=30")
	}
	argv = append(argv,
		"!", "video/x-h264,stream-format=byte-stream,alignment=au",
		"!", "fdsink", "fd=1", "sync=false",
	)
	return argv
}

// VideoDecoderArgv monta o comando gst-launch-1.0 que decodifica H.264 Annex-B
// do stdin e emite quadros PNG no stdout.
func VideoDecoderArgv(dec string) []string {
	return []string{
		"gst-launch-1.0", "-q",
		"fdsrc", "fd=0",
		"!", "h264parse",
		"!", dec,
		"!", "videoconvert",
		"!", "videoscale",
		"!", "video/x-raw,width=480,height=270",
		"!", "videorate",
		"!", "video/x-raw,framerate=10/1",
		"!", "pngenc",
		"!", "fdsink", "fd=1", "sync=false",
	}
}

// videoProc é um processo filho gst-launch-1.0 com pipes opcionais de stdin e stdout.
type videoProc struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *os.File
	done   chan struct{}
}

func startVideoProc(argv []string, needStdin, needStdout bool, stderr io.Writer) (*videoProc, error) {
	if len(argv) == 0 {
		return nil, errors.New("comando vazio")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	// Pdeathsig garante que nenhum gst-launch-1.0 fique órfão se o daemon morrer.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}

	p := &videoProc{cmd: cmd, done: make(chan struct{})}
	var closeParentOnErr []*os.File
	var closeAfterStart []*os.File

	cleanupErr := func() {
		for _, f := range closeParentOnErr {
			_ = f.Close()
		}
		for _, f := range closeAfterStart {
			_ = f.Close()
		}
	}

	if needStdin {
		r, w, err := os.Pipe()
		if err != nil {
			cleanupErr()
			return nil, err
		}
		cmd.Stdin = r
		p.stdin = w
		closeParentOnErr = append(closeParentOnErr, w)
		closeAfterStart = append(closeAfterStart, r)
	}
	if needStdout {
		r, w, err := os.Pipe()
		if err != nil {
			cleanupErr()
			return nil, err
		}
		cmd.Stdout = w
		p.stdout = r
		closeParentOnErr = append(closeParentOnErr, r)
		closeAfterStart = append(closeAfterStart, w)
	}

	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		_ = cmd.Wait()
		close(p.done)
	}()
	if err := <-started; err != nil {
		cleanupErr()
		return nil, fmt.Errorf("iniciar %s: %w", argv[0], err)
	}
	for _, f := range closeAfterStart {
		_ = f.Close()
	}
	return p, nil
}

func (p *videoProc) stop() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	_ = p.cmd.Process.Kill()
	<-p.done
	if p.stdout != nil {
		_ = p.stdout.Close()
	}
}

// findStartCode devolve o índice e o tamanho (3 ou 4) do primeiro start code Annex-B em b[from:].
func findStartCode(b []byte, from int) (idx, size int) {
	n := len(b)
	for i := from; i+2 < n; i++ {
		if b[i] == 0 && b[i+1] == 0 {
			if b[i+2] == 1 {
				return i, 3
			}
			if i+3 < n && b[i+2] == 0 && b[i+3] == 1 {
				return i, 4
			}
		}
	}
	return -1, 0
}

// annexBSplitter separa um fluxo contínuo Annex-B em Access Units H.264 completas,
// agrupando SPS/PPS/SEI com o slice VCL seguinte (NAL types 1 ou 5).
type annexBSplitter struct {
	buf []byte
	au  []byte
}

func (s *annexBSplitter) feed(data []byte) [][]byte {
	if len(data) == 0 {
		return nil
	}
	s.buf = append(s.buf, data...)
	if len(s.buf) > maxAUBytes {
		// Evita acúmulo infinito em stream inválido: descarta até o último start code válido.
		last, _ := findStartCode(s.buf, max(0, len(s.buf)-maxAUBytes/2))
		if last >= 0 {
			s.buf = append(s.buf[:0], s.buf[last:]...)
		} else {
			s.buf = s.buf[:0]
		}
		s.au = s.au[:0]
	}

	var out [][]byte
	for {
		first, firstSize := findStartCode(s.buf, 0)
		if first < 0 {
			// Mantém até 3 bytes finais caso um start code esteja partido entre leituras.
			if len(s.buf) > 3 {
				s.buf = append(s.buf[:0], s.buf[len(s.buf)-3:]...)
			}
			break
		}
		if first > 0 {
			s.buf = append(s.buf[:0], s.buf[first:]...)
			first = 0
		}
		next, _ := findStartCode(s.buf, firstSize)
		if next < 0 {
			break
		}
		nal := s.buf[first:next]
		nalType := byte(0)
		if firstSize < len(nal) {
			nalType = nal[firstSize] & 0x1F
		}
		if len(s.au)+len(nal) > maxAUBytes {
			s.au = s.au[:0]
		}
		s.au = append(s.au, nal...)
		s.buf = append(s.buf[:0], s.buf[next:]...)

		// Agrupa SPS/PPS/SEI/AUD com o slice VCL (1 = non-IDR, 5 = IDR).
		if nalType == 1 || nalType == 5 {
			unit := make([]byte, len(s.au))
			copy(unit, s.au)
			out = append(out, unit)
			s.au = s.au[:0]
		}
	}
	return out
}

// Camera captura vídeo da webcam via gst-launch-1.0 e entrega Access Units H.264 Annex-B.
type Camera struct {
	argv   []string
	stderr io.Writer
	onAU   func([]byte) error
	onFail func()

	mu     sync.Mutex
	p      *videoProc
	closed bool
	done   chan struct{}
}

// NewCamera cria uma câmera pronta para iniciar com Start.
func NewCamera(argv []string, stderr io.Writer, onAU func([]byte) error, onFail func()) (*Camera, error) {
	if len(argv) == 0 {
		return nil, errors.New("comando de câmera vazio")
	}
	return &Camera{argv: argv, stderr: stderr, onAU: onAU, onFail: onFail}, nil
}

// Start inicia o processo de captura da webcam. Depois de Close não inicia mais.
func (c *Camera) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errVideoClosed
	}
	if c.p != nil {
		return nil
	}
	p, err := startVideoProc(c.argv, false, true, c.stderr)
	if err != nil {
		return err
	}
	c.p = p
	done := make(chan struct{})
	c.done = done
	go c.readLoop(p, done)
	return nil
}

func (c *Camera) readLoop(p *videoProc, done chan struct{}) {
	defer close(done)
	var sp annexBSplitter
	buf := make([]byte, 32*1024)
	for {
		n, err := p.stdout.Read(buf)
		if n > 0 {
			for _, au := range sp.feed(buf[:n]) {
				if c.onAU != nil {
					_ = c.onAU(au)
				}
			}
		}
		if err != nil {
			break
		}
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if !closed && c.onFail != nil {
		c.onFail()
	}
}

// Close encerra a câmera de forma idempotente.
func (c *Camera) Close() error {
	c.mu.Lock()
	if c.closed && c.p == nil {
		done := c.done
		c.mu.Unlock()
		if done != nil {
			<-done
		}
		return nil
	}
	c.closed = true
	p := c.p
	c.p = nil
	done := c.done
	c.mu.Unlock()
	if p != nil {
		p.stop()
	}
	if done != nil {
		<-done
	}
	return nil
}

type pngFrame struct {
	data   []byte
	width  int
	height int
}

// pngExtractor extrai imagens PNG completas de um fluxo contínuo.
type pngExtractor struct {
	buf []byte
}

func (e *pngExtractor) feed(data []byte) []pngFrame {
	if len(data) == 0 {
		return nil
	}
	e.buf = append(e.buf, data...)
	if len(e.buf) > maxPNGBytes {
		idx := bytes.LastIndex(e.buf, pngSignature)
		if idx >= 0 {
			e.buf = append(e.buf[:0], e.buf[idx:]...)
		} else {
			e.buf = e.buf[:0]
		}
	}

	var out []pngFrame
	for {
		start := bytes.Index(e.buf, pngSignature)
		if start < 0 {
			if len(e.buf) > len(pngSignature)-1 {
				e.buf = append(e.buf[:0], e.buf[len(e.buf)-(len(pngSignature)-1):]...)
			}
			break
		}
		if start > 0 {
			e.buf = append(e.buf[:0], e.buf[start:]...)
		}
		pos := len(pngSignature)
		var width, height int
		complete := false
		corrupt := false
		for pos+8 <= len(e.buf) {
			length := int(binary.BigEndian.Uint32(e.buf[pos : pos+4]))
			if length < 0 || length > maxPNGBytes {
				corrupt = true
				break
			}
			chunkEnd := pos + 12 + length
			if chunkEnd > len(e.buf) {
				break
			}
			chunkType := e.buf[pos+4 : pos+8]
			if bytes.Equal(chunkType, pngIHDR) && length >= 8 {
				width = int(binary.BigEndian.Uint32(e.buf[pos+8 : pos+12]))
				height = int(binary.BigEndian.Uint32(e.buf[pos+12 : pos+16]))
			}
			pos = chunkEnd
			if bytes.Equal(chunkType, pngIEND) {
				complete = true
				break
			}
		}
		if corrupt {
			e.buf = append(e.buf[:0], e.buf[len(pngSignature):]...)
			continue
		}
		if !complete {
			break
		}
		frame := make([]byte, pos)
		copy(frame, e.buf[:pos])
		out = append(out, pngFrame{data: frame, width: width, height: height})
		e.buf = append(e.buf[:0], e.buf[pos:]...)
	}
	return out
}

// VideoDecoder implementa meowcaller.VideoSink sem importar meowcaller.
// Recebe Access Units H.264 Annex-B e grava quadros PNG em alternância no disco.
type VideoDecoder struct {
	dir     string
	onFrame func(path string, w, h int)
	onFail  func()

	q           chan []byte
	quit        chan struct{}
	writeExited chan struct{}
	readExited  chan struct{}

	mu     sync.Mutex
	p      *videoProc
	closed bool
	ring   int
}

// NewVideoDecoder inicia o processo de decodificação H.264 → PNG.
func NewVideoDecoder(argv []string, dir string, stderr io.Writer, onFrame func(path string, w, h int), onFail func()) (*VideoDecoder, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p, err := startVideoProc(argv, true, true, stderr)
	if err != nil {
		return nil, err
	}
	d := &VideoDecoder{
		dir:         dir,
		onFrame:     onFrame,
		onFail:      onFail,
		q:           make(chan []byte, videoQueueLen),
		quit:        make(chan struct{}),
		writeExited: make(chan struct{}),
		readExited:  make(chan struct{}),
		p:           p,
	}
	go d.writeLoop(p)
	go d.readLoop(p)
	return d, nil
}

// WriteVideo enfileira uma Access Unit H.264 sem bloquear a goroutine RTP.
func (d *VideoDecoder) WriteVideo(au []byte) error {
	if len(au) == 0 {
		return nil
	}
	cp := make([]byte, len(au))
	copy(cp, au)
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return nil
	}
	pushDropOld(d.q, cp)
	return nil
}

func (d *VideoDecoder) writeLoop(p *videoProc) {
	defer close(d.writeExited)
	for {
		select {
		case <-d.quit:
			return
		case <-p.done:
			return
		case au := <-d.q:
			if _, err := p.stdin.Write(au); err != nil {
				return
			}
		}
	}
}

func (d *VideoDecoder) readLoop(p *videoProc) {
	defer close(d.readExited)
	var ex pngExtractor
	buf := make([]byte, 32*1024)
	for {
		n, err := p.stdout.Read(buf)
		if n > 0 {
			for _, f := range ex.feed(buf[:n]) {
				path, werr := d.writeRingFrame(f.data)
				if werr == nil && d.onFrame != nil {
					d.onFrame(path, f.width, f.height)
				}
			}
		}
		if err != nil {
			break
		}
	}
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if !closed && d.onFail != nil {
		d.onFail()
	}
}

func (d *VideoDecoder) writeRingFrame(data []byte) (string, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return "", errVideoClosed
	}
	slot := d.ring
	d.ring = (d.ring + 1) % 2
	d.mu.Unlock()

	dst := filepath.Join(d.dir, fmt.Sprintf("frame-%d.png", slot))
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return dst, nil
}

// Close encerra o decoder de forma idempotente e apaga os arquivos frame-*.png.
func (d *VideoDecoder) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		<-d.writeExited
		<-d.readExited
		return nil
	}
	d.closed = true
	p := d.p
	d.p = nil
	d.mu.Unlock()

	close(d.quit)
	if p != nil {
		p.stop()
	}
	<-d.writeExited
	<-d.readExited

	for _, slot := range []int{0, 1} {
		dst := filepath.Join(d.dir, fmt.Sprintf("frame-%d.png", slot))
		_ = os.Remove(dst)
		_ = os.Remove(dst + ".tmp")
	}
	_ = os.Remove(d.dir)
	return nil
}
