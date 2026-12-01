package voice

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

// reader faz o papel do gst: recebe o que o Speaker escreve e marca a hora.
type reader struct {
	mu     sync.Mutex
	data   []byte
	chunks []chunk
	eof    chan struct{}
}

type chunk struct {
	end int // bytes recebidos até aqui
	at  time.Time
}

// newReaderSpeaker usa um processo de verdade (cat) que repassa a um FIFO.
func newReaderSpeaker(t *testing.T) (*Speaker, *reader) {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), "saida")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &reader{eof: make(chan struct{})}
	opened := make(chan error, 1)
	go func() {
		defer close(r.eof)
		f, err := os.Open(fifo) // espera o cat abrir a outra ponta
		opened <- err
		if err != nil {
			return
		}
		defer f.Close()
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				r.mu.Lock()
				r.data = append(r.data, buf[:n]...)
				r.chunks = append(r.chunks, chunk{len(r.data), time.Now()})
				r.mu.Unlock()
			}
			if err != nil {
				if err != io.EOF {
					t.Error(err)
				}
				return
			}
		}
	}()
	s, err := NewSpeaker([]string{"sh", "-c", `exec cat > "$0"`, fifo}, io.Discard, nil,
		func() { t.Error("falha avisada") })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	select {
	case err := <-opened:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("o leitor não abriu")
	}
	return s, r
}

func (r *reader) samples() []float32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return s16ToFloat(r.data[:len(r.data)&^1])
}

// arrival é a hora em que a amostra i chegou.
func (r *reader) arrival(i int) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, _ := slices.BinarySearchFunc(r.chunks, 2*i+1, func(c chunk, b int) int { return c.end - b })
	return r.chunks[j].at
}

// speech devolve blocos sem nenhuma amostra zero, numerados para provar que
// chegam inteiros e em ordem.
func speech(blocks, size int, start *int) (frames [][]float32, all []float32) {
	for range blocks {
		f := make([]float32, size)
		for i := range f {
			f[i] = float32(1+*start%30000) / 32768
			*start++
		}
		frames = append(frames, f)
		all = append(all, f...)
	}
	return frames, all
}

// send entrega um bloco a cada period, com prazos absolutos.
func send(s *Speaker, frames [][]float32, period time.Duration) {
	next := time.Now()
	for _, f := range frames {
		time.Sleep(time.Until(next))
		s.WriteFrame(f)
		next = next.Add(period)
	}
}

// span devolve os índices da primeira amostra de first e da posterior à última
// de last dentro do que foi lido.
func span(t *testing.T, got, first, last []float32) (int, int) {
	t.Helper()
	i := slices.Index(got, first[0])
	j := slices.Index(got, last[len(last)-1])
	if i < 0 || j < 0 {
		t.Fatal("a fala não chegou inteira")
	}
	return i, j + 1
}

func TestPauseIsFilledWithPacedSilence(t *testing.T) {
	s, r := newReaderSpeaker(t)
	n := 0
	framesA, a := speech(6, frameSamples, &n)
	framesB, b := speech(6, frameSamples, &n)
	send(s, framesA, 60*time.Millisecond)
	time.Sleep(60*time.Millisecond + time.Second) // fim do último quadro + 1 s
	send(s, framesB, 60*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	got := r.samples()

	aStart, aEnd := span(t, got, a, a)
	bStart, bEnd := span(t, got, b, b)
	if !slices.Equal(got[aStart:aEnd], a) || !slices.Equal(got[bStart:bEnd], b) {
		t.Fatal("amostras da fala perdidas, fora de ordem ou entremeadas de silêncio")
	}
	gap := got[aEnd:bStart]
	if rms(gap) != 0 {
		t.Fatal("a pausa não é silêncio")
	}
	if len(gap)%frameSamples != 0 {
		t.Fatalf("silêncio com %d amostras: não são quadros inteiros", len(gap))
	}
	length := time.Duration(len(gap)) * time.Second / sampleRate
	if length < 840*time.Millisecond || length > 1140*time.Millisecond {
		t.Fatalf("a pausa de 1 s recebeu %v de silêncio", length)
	}
	// No ritmo: os quadros de silêncio chegam espalhados, não numa rajada.
	paced := r.arrival(bStart - 1).Sub(r.arrival(aEnd))
	if want := length - frameDuration; paced < want-150*time.Millisecond || paced > want+150*time.Millisecond {
		t.Fatalf("%v de silêncio chegaram em %v", length, paced)
	}
	for i := aEnd; i+3*frameSamples < bStart; i += frameSamples {
		if d := r.arrival(i + 3*frameSamples).Sub(r.arrival(i)); d < 90*time.Millisecond {
			t.Fatalf("rajada de silêncio: quatro quadros em %v", d)
		}
	}
	// A fala volta na hora, sem esperar o próximo prazo do silêncio.
	if lag := r.arrival(bStart).Sub(r.arrival(aStart)); lag > 6*60*time.Millisecond+time.Second+150*time.Millisecond {
		t.Fatalf("a segunda fala atrasou: %v", lag)
	}
}

func TestRegularSpeechGetsNoSilence(t *testing.T) {
	for name, c := range map[string]struct {
		blocks, size int
	}{
		"quadros de 60 ms": {25, frameSamples},
		"blocos de 180 ms": {8, 3 * frameSamples},
	} {
		t.Run(name, func(t *testing.T) {
			s, r := newReaderSpeaker(t)
			n := 0
			frames, all := speech(c.blocks, c.size, &n)
			send(s, frames, time.Duration(c.size)*time.Second/sampleRate)
			time.Sleep(40 * time.Millisecond)
			got := r.samples()
			i, j := span(t, got, all, all)
			if !slices.Equal(got[i:j], all) {
				t.Fatalf("silêncio ou perda no meio: %d amostras para %d de fala", j-i, len(all))
			}
		})
	}
}
