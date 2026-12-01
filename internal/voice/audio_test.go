package voice

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Processos de mentira: os testes nunca abrem o microfone nem tocam som.
var (
	silentMic = []string{"sleep", "60"}
	zeroMic   = []string{"cat", "/dev/zero"}
	noiseMic  = []string{"sh", "-c", `exec tr '\0' '@' </dev/zero`}
	stuckSpk  = []string{"sleep", "60"} // nunca lê a entrada
	sinkSpk   = []string{"sh", "-c", "exec cat >/dev/null"}
)

func TestConversionRoundTrip(t *testing.T) {
	in := make([]byte, 0, 1<<17)
	for v := math.MinInt16; v <= math.MaxInt16; v++ {
		in = append(in, byte(v), byte(v>>8))
	}
	if !bytes.Equal(floatToS16(s16ToFloat(in)), in) {
		t.Fatal("ida e volta alterou amostras")
	}
	if f := s16ToFloat([]byte{0, 0x80, 0xff, 0x7f}); f[0] != -1 || f[1] != 32767.0/32768 {
		t.Fatalf("extremos: %v", f)
	}
}

func TestConversionClamps(t *testing.T) {
	got := s16ToFloat(floatToS16([]float32{2, -2, 1, float32(math.NaN()), float32(math.Inf(1))}))
	top := float32(32767.0 / 32768)
	want := []float32{top, -1, top, 0, top}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("amostra %d: %v, esperado %v", i, got[i], want[i])
		}
	}
}

func readFrame(t *testing.T, m *Mic) []float32 {
	t.Helper()
	start := time.Now()
	f, err := m.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame devolveu erro: %v", err)
	}
	if len(f) != frameSamples {
		t.Fatalf("quadro com %d amostras", len(f))
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("ReadFrame bloqueou %v", d)
	}
	return f
}

func waitVoice(t *testing.T, m *Mic) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for rms(readFrame(t, m)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("o áudio do microfone não chegou")
		}
	}
}

func TestFrameAlwaysFull(t *testing.T) {
	for name, argv := range map[string][]string{
		"sem dados":      silentMic,
		"dados":          zeroMic,
		"processo morre": {"head", "-c", "100", "/dev/zero"},
	} {
		t.Run(name, func(t *testing.T) {
			m := NewMic(argv, io.Discard, nil)
			defer m.Close()
			readFrame(t, m) // antes de abrir
			if err := m.Start(); err != nil {
				t.Fatal(err)
			}
			for range 8 {
				readFrame(t, m)
			}
			m.Close()
			readFrame(t, m) // depois de fechar também não há io.EOF
		})
	}
}

func TestMicOpensOnlyOnStart(t *testing.T) {
	m := NewMic(zeroMic, io.Discard, nil)
	readFrame(t, m)
	if m.p != nil {
		t.Fatal("processo iniciado sem Start")
	}
	m.Close()
	if err := m.Start(); !errors.Is(err, errAudioClosed) || m.p != nil {
		t.Fatalf("Start depois de Close: %v", err)
	}
}

func TestMuteIsSilence(t *testing.T) {
	m := NewMic(noiseMic, io.Discard, nil)
	defer m.Close()
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	m.CountFrames()
	waitVoice(t, m)
	if !m.ToggleMute() {
		t.Fatal("mudo não ligou")
	}
	voiced, sent := m.voiced.Load(), m.sent.Load()
	for range 10 {
		if rms(readFrame(t, m)) != 0 {
			t.Fatal("áudio vazou no mudo")
		}
	}
	if m.voiced.Load() != voiced || m.sent.Load() != sent+10 {
		t.Fatal("contagem errada no mudo")
	}
	if m.ToggleMute() {
		t.Fatal("mudo não desligou")
	}
	waitVoice(t, m)
}

func TestFullQueueDropsOldestWithoutBlocking(t *testing.T) {
	q := make(chan int, 3)
	for i := range 10 {
		pushDropOld(q, i)
	}
	for _, want := range []int{7, 8, 9} {
		if got := <-q; got != want {
			t.Fatalf("fila devolveu %d, esperado %d", got, want)
		}
	}
}

func TestStuckSpeakerDoesNotBlock(t *testing.T) {
	s, err := NewSpeaker(stuckSpk, io.Discard, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	frame := make([]float32, frameSamples)
	frame[0] = 0.5
	start := time.Now()
	for range 500 {
		s.WriteFrame(frame)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("WriteFrame bloqueou a rede por %v", d)
	}
	st := s.Stats()
	if st.Frames != 500 || st.Dropped == 0 || st.MaxRMS == 0 || st.FirstAt.IsZero() {
		t.Fatalf("estatísticas: %+v", st)
	}
	closed := make(chan struct{})
	go func() { s.Close(); s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close travou com o pipe cheio")
	}
	s.WriteFrame(frame)
	if s.Stats().Frames != 500 {
		t.Fatal("contou quadro depois de fechado")
	}
}

func assertGone(t *testing.T, p *proc) {
	t.Helper()
	select {
	case <-p.done:
	default:
		t.Fatal("processo não foi recolhido")
	}
	if err := syscall.Kill(p.cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("processo ainda existe: %v", err)
	}
}

func TestProcessesEndOnClose(t *testing.T) {
	m := NewMic(silentMic, io.Discard, func() { t.Error("falha avisada num fechamento normal") })
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	s, err := NewSpeaker(sinkSpk, io.Discard, nil, func() { t.Error("falha avisada num fechamento normal") })
	if err != nil {
		t.Fatal(err)
	}
	mp, sp := m.p, s.p
	m.Close()
	m.Close()
	s.Close()
	assertGone(t, mp)
	assertGone(t, sp)
	time.Sleep(50 * time.Millisecond)
}

// Valida a sintaxe dos pipelines reais com o gst instalado, trocando só as
// pontas que tocariam no hardware.
func TestGstPipelines(t *testing.T) {
	if _, err := exec.LookPath("gst-launch-1.0"); err != nil {
		t.Skip("sem gst-launch-1.0")
	}
	swap := func(argv []string, element, with string, props int) []string {
		for i, a := range argv {
			if a == element {
				out := append([]string{}, argv[:i]...)
				out = append(out, strings.Fields(with)...)
				return append(out, argv[i+1+props:]...)
			}
		}
		t.Fatalf("sem %s", element)
		return nil
	}
	var stderr bytes.Buffer
	m := NewMic(swap(MicArgv, "pulsesrc", "audiotestsrc is-live=true samplesperbuffer=320", 2), &stderr, nil)
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	mp := m.p
	waitVoice(t, m)
	m.Close()
	assertGone(t, mp)

	failed := make(chan struct{}, 1)
	s, err := NewSpeaker(swap(SpeakerArgv, "pulsesink", "fakesink", 3), &stderr, nil, func() { failed <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	sp := s.p
	for range 15 {
		s.WriteFrame(make([]float32, frameSamples))
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-failed:
		s.Close()
		t.Fatalf("pipeline do alto-falante morreu: %s", stderr.String())
	case <-sp.done:
		s.Close()
		t.Fatalf("pipeline do alto-falante morreu: %s", stderr.String())
	default:
	}
	s.Close()
	assertGone(t, sp)
}
