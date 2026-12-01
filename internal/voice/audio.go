// Package voice é o áudio das chamadas de voz: microfone e alto-falante por
// processos gst-launch ligados ao PulseAudio/PipeWire. Os tipos cumprem as
// interfaces AudioSource e AudioSink da meowcaller sem importá-la.
package voice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	frameSamples = 960 // 60 ms a 16 kHz, o mesmo que meowcaller.FrameSamples
	frameBytes   = frameSamples * 2

	micQueueLen     = 3
	speakerQueueLen = 5
	// micWait é o máximo que ReadFrame espera pelo microfone: absorve o jitter
	// entre o relógio do pulsesrc e o ticker de envio, bem abaixo de 60 ms.
	micWait = 20 * time.Millisecond
	// Sem quadro por silenceAfter, o alto-falante recebe silêncio no ritmo real.
	// Parado, o pulsesink sofre underrun e, na volta, descarta o começo da fala.
	silenceAfter  = 100 * time.Millisecond
	frameDuration = frameSamples * time.Second / sampleRate
	sampleRate    = 16000
	// pipeBytes encolhe o buffer do pipe (padrão 64 KiB = 2 s de áudio), que
	// de outro modo acumularia atraso escondido.
	pipeBytes = 4096
)

// MicArgv captura do microfone padrão e escreve PCM na saída.
var MicArgv = []string{
	"gst-launch-1.0", "-q",
	"pulsesrc", "buffer-time=80000", "latency-time=20000",
	"!", "audioconvert", "!", "audioresample",
	"!", "audio/x-raw,format=S16LE,layout=interleaved,rate=16000,channels=1",
	"!", "fdsink", "fd=1", "sync=false",
}

// SpeakerArgv toca na saída padrão o PCM lido da entrada.
var SpeakerArgv = []string{
	"gst-launch-1.0", "-q",
	"fdsrc", "fd=0", "blocksize=640",
	"!", "rawaudioparse", "use-sink-caps=false", "format=pcm", "pcm-format=s16le", "sample-rate=16000", "num-channels=1",
	"!", "audioconvert", "!", "audioresample",
	"!", "pulsesink", "buffer-time=80000", "latency-time=20000", "sync=false",
}

var errAudioClosed = errors.New("áudio já encerrado")

func s16ToFloat(b []byte) []float32 {
	out := make([]float32, len(b)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(b[2*i:]))) / 32768
	}
	return out
}

func floatToS16(f []float32) []byte {
	out := make([]byte, len(f)*2)
	for i, s := range f {
		v := float64(s) * 32768
		switch {
		case math.IsNaN(v):
			v = 0
		case v > math.MaxInt16:
			v = math.MaxInt16
		case v < math.MinInt16:
			v = math.MinInt16
		}
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(math.Round(v))))
	}
	return out
}

func rms(f []float32) float64 {
	if len(f) == 0 {
		return 0
	}
	var sum float64
	for _, s := range f {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(len(f)))
}

// pushDropOld enfileira sem nunca bloquear, descartando o item mais antigo.
func pushDropOld[T any](q chan T, v T) (dropped bool) {
	for {
		select {
		case q <- v:
			return dropped
		default:
		}
		select {
		case <-q:
			dropped = true
		default:
		}
	}
}

// proc é um gst-launch ligado ao programa por um pipe.
type proc struct {
	cmd  *exec.Cmd
	pipe *os.File // nossa ponta: leitura do microfone ou escrita no alto-falante
	done chan struct{}
}

func startProc(argv []string, capture bool, stderr io.Writer) (*proc, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	_, _ = unix.FcntlInt(w.Fd(), unix.F_SETPIPE_SZ, pipeBytes)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	// Setpgid: o Ctrl+C do terminal chega só a nós. Pdeathsig: se morrermos sem
	// limpar, o kernel derruba o gst e o microfone não fica aberto.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	ours, theirs := w, r
	if capture {
		ours, theirs = r, w
		cmd.Stdout = theirs
	} else {
		cmd.Stdin = theirs
	}
	p := &proc{cmd: cmd, pipe: ours, done: make(chan struct{})}
	started := make(chan error, 1)
	go func() {
		// O Pdeathsig dispara quando morre a thread que criou o filho, não o
		// processo: a goroutine fica presa a ela até o filho acabar. Sem
		// UnlockOSThread, a thread é descartada junto com a goroutine.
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
		r.Close()
		w.Close()
		return nil, fmt.Errorf("iniciar %s: %w", argv[0], err)
	}
	theirs.Close()
	return p, nil
}

// stop mata o processo e só volta depois de ele ter sido recolhido.
func (p *proc) stop() {
	_ = p.cmd.Process.Kill()
	<-p.done
	_ = p.pipe.Close()
}

// Mic é o meowcaller.AudioSource. Antes de Start devolve só silêncio, porque a
// biblioteca pode puxar quadros enquanto a chamada ainda não foi atendida.
type Mic struct {
	argv   []string
	stderr io.Writer
	onFail func()

	mu     sync.Mutex
	p      *proc
	closed bool

	q        chan []float32
	running  atomic.Bool
	muted    atomic.Bool
	counting atomic.Bool
	sent     atomic.Int64 // quadros entregues ao codificador depois de atender
	voiced   atomic.Int64 // desses, quantos vieram do microfone
}

func NewMic(argv []string, stderr io.Writer, onFail func()) *Mic {
	return &Mic{argv: argv, stderr: stderr, onFail: onFail, q: make(chan []float32, micQueueLen)}
}

// CountFrames começa a contar os quadros enviados.
func (m *Mic) CountFrames() { m.counting.Store(true) }

// Counts devolve os quadros entregues desde CountFrames e quantos deles vieram
// do microfone (o resto é silêncio).
func (m *Mic) Counts() (sent, voiced int64) { return m.sent.Load(), m.voiced.Load() }

// Start abre o microfone. Depois de Close não abre mais nada.
func (m *Mic) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errAudioClosed
	}
	if m.p != nil {
		return nil
	}
	p, err := startProc(m.argv, true, m.stderr)
	if err != nil {
		return err
	}
	m.p = p
	m.running.Store(true)
	go m.capture(p)
	return nil
}

func (m *Mic) capture(p *proc) {
	buf := make([]byte, frameBytes)
	for {
		if _, err := io.ReadFull(p.pipe, buf); err != nil {
			break
		}
		pushDropOld(m.q, s16ToFloat(buf))
	}
	m.running.Store(false)
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if !closed && m.onFail != nil {
		m.onFail()
	}
}

// ReadFrame devolve sempre um quadro inteiro e nunca erro: no mudo, sem
// microfone ou sem dados, é silêncio. Nunca espera mais que micWait.
func (m *Mic) ReadFrame() ([]float32, error) {
	counting := m.counting.Load()
	if counting {
		m.sent.Add(1)
	}
	if m.muted.Load() {
		select { // consome para não tocar áudio velho ao sair do mudo
		case <-m.q:
		default:
		}
		return make([]float32, frameSamples), nil
	}
	if !m.running.Load() {
		return make([]float32, frameSamples), nil
	}
	t := time.NewTimer(micWait)
	defer t.Stop()
	select {
	case f := <-m.q:
		if m.muted.Load() {
			break
		}
		if counting {
			m.voiced.Add(1)
		}
		return f, nil
	case <-t.C:
	}
	return make([]float32, frameSamples), nil
}

// ToggleMute inverte o mudo e devolve o novo estado.
func (m *Mic) ToggleMute() bool {
	for {
		old := m.muted.Load()
		if m.muted.CompareAndSwap(old, !old) {
			return !old
		}
	}
}

func (m *Mic) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.running.Store(false)
	if m.p != nil {
		m.p.stop()
		m.p = nil
	}
	return nil
}

// SpeakerStats resume o áudio recebido. Nenhuma amostra é guardada.
type SpeakerStats struct {
	Frames   int64
	Dropped  int64
	FirstAt  time.Time
	MaxRMS   float64
	MaxQueue int   // maior ocupação da fila, em blocos
	Filled   int64 // quadros de silêncio escritos; fora de Frames e MaxRMS
}

// Speaker é o meowcaller.AudioSink. WriteFrame roda no laço que lê a rede.
type Speaker struct {
	onFirst func()

	q      chan []byte
	quit   chan struct{}
	exited chan struct{} // fechado quando play retorna

	mu     sync.Mutex
	p      *proc
	closed bool
	stats  SpeakerStats
}

func NewSpeaker(argv []string, stderr io.Writer, onFirst, onFail func()) (*Speaker, error) {
	p, err := startProc(argv, false, stderr)
	if err != nil {
		return nil, err
	}
	s := &Speaker{
		onFirst: onFirst, p: p,
		q: make(chan []byte, speakerQueueLen), quit: make(chan struct{}), exited: make(chan struct{}),
	}
	go s.play(p, onFail)
	return s, nil
}

// play é a única goroutine que escreve no pipe. Ela não deixa a entrada do gst
// parar: nas pausas, escreve silêncio com prazos absolutos.
func (s *Speaker) play(p *proc, onFail func()) {
	defer close(s.exited)
	silence := make([]byte, frameBytes)
	due := time.Now().Add(silenceAfter) // quando o próximo silêncio é devido
	timer := time.NewTimer(silenceAfter)
	defer timer.Stop()
	for {
		var b []byte
		select {
		case <-s.quit:
			return
		case <-p.done:
			s.failed(onFail)
			return
		case b = <-s.q:
		case <-timer.C:
			select { // um quadro que chegou junto com o prazo tem preferência
			case b = <-s.q:
			default:
			}
		}
		filling := b == nil
		if filling {
			b = silence
		}
		if _, err := p.pipe.Write(b); err != nil {
			s.failed(onFail)
			return
		}
		if filling {
			s.mu.Lock()
			s.stats.Filled++
			s.mu.Unlock()
			due = due.Add(frameDuration)
			// Depois de uma escrita presa, não repõe o atraso em rajada: isso
			// viraria latência.
			if now := time.Now(); now.Sub(due) > frameDuration {
				due = now.Add(frameDuration)
			}
		} else {
			// Um bloco maior que um quadro cobre mais tempo: o silêncio só
			// entra depois de ele acabar, com a mesma folga de 40 ms.
			length := time.Duration(len(b)/2) * time.Second / sampleRate
			due = time.Now().Add(max(silenceAfter, length+silenceAfter-frameDuration))
		}
		timer.Reset(time.Until(due))
	}
}

// failed avisa que o alto-falante parou, a não ser que tenha sido Close.
func (s *Speaker) failed(onFail func()) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if !closed && onFail != nil {
		onFail()
	}
}

// WriteFrame nunca bloqueia: se o alto-falante atrasar, o áudio mais antigo cai.
func (s *Speaker) WriteFrame(frame []float32) error {
	level := rms(frame)
	b := floatToS16(frame) // cópia: a biblioteca pode reutilizar o slice
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	first := s.stats.Frames == 0
	if first {
		s.stats.FirstAt = time.Now()
	}
	s.stats.Frames++
	s.stats.MaxRMS = max(s.stats.MaxRMS, level)
	if pushDropOld(s.q, b) {
		s.stats.Dropped++
	}
	s.stats.MaxQueue = max(s.stats.MaxQueue, len(s.q))
	s.mu.Unlock()
	if first && s.onFirst != nil {
		go s.onFirst()
	}
	return nil
}

func (s *Speaker) Stats() SpeakerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *Speaker) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.exited
		return nil
	}
	s.closed = true
	p := s.p
	s.mu.Unlock()
	close(s.quit)
	p.stop() // também destrava um Write preso no pipe cheio
	<-s.exited
	return nil
}
