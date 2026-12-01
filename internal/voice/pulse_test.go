package voice

import (
	"bytes"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func pactl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("pactl", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("pactl %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// soundPerBurst separa a gravação em trechos com som (um intervalo calado maior
// que 350 ms separa dois; a menor pausa do teste é de 500 ms) e devolve quantos
// milissegundos de som há em cada um, em janelas de 10 ms.
func soundPerBurst(pcm []float32) []int {
	const window, splitGap = 160, 35
	var out []int
	quiet := splitGap + 1
	for i := 0; i+window <= len(pcm); i += window {
		if rms(pcm[i:i+window]) < 0.02 {
			quiet++
			continue
		}
		if quiet > splitGap {
			out = append(out, 0)
		}
		quiet = 0
		out[len(out)-1] += 10
	}
	return out
}

// Toca no PulseAudio de verdade, num sink nulo próprio: nada sai nas caixas e o
// microfone não é aberto (a gravação é do monitor desse sink).
func TestPulseKeepsSpeechAfterPauses(t *testing.T) {
	if os.Getenv("ZAPTERM_PULSE_TEST") != "1" {
		t.Skip("defina ZAPTERM_PULSE_TEST=1 para usar o PulseAudio")
	}
	before := pactl(t, "get-default-sink")
	sink := "zapterm_voice_test_" + strconv.Itoa(os.Getpid())
	module := pactl(t, "load-module", "module-null-sink", "sink_name="+sink)
	// Registrado primeiro, roda por último: depois de parec e alto-falante.
	t.Cleanup(func() {
		pactl(t, "unload-module", module)
		if strings.Contains(pactl(t, "list", "short", "sinks"), sink) {
			t.Error("o sink nulo continua carregado")
		}
		if after := pactl(t, "get-default-sink"); after != before {
			t.Errorf("a saída padrão mudou: %s -> %s", before, after)
		}
	})
	if now := pactl(t, "get-default-sink"); now != before {
		t.Fatalf("carregar o sink mudou a saída padrão para %s", now)
	}

	var recorded, stderr bytes.Buffer
	rec := exec.Command("parec", "--device="+sink+".monitor", "--raw",
		"--format=s16le", "--rate=16000", "--channels=1", "--latency-msec=20")
	rec.Stdout, rec.Stderr = &recorded, &stderr
	if err := rec.Start(); err != nil {
		t.Fatal(err)
	}
	stopRec := func() {
		if rec.ProcessState == nil {
			_ = rec.Process.Signal(os.Interrupt)
			_ = rec.Wait()
		}
	}
	t.Cleanup(stopRec)
	time.Sleep(500 * time.Millisecond)

	var gstErr bytes.Buffer
	spk, err := NewSpeaker(append(slices.Clone(SpeakerArgv), "device="+sink), io.Writer(&gstErr), nil,
		func() { t.Error("o alto-falante parou") })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { spk.Close() })
	time.Sleep(time.Second)

	const frames = 33 // 1980 ms
	pauses := []time.Duration{0, 500 * time.Millisecond, 3 * time.Second, 3 * time.Second, 6 * time.Second}
	next := time.Now()
	n := 0
	for _, pause := range pauses {
		next = next.Add(pause)
		for range frames {
			time.Sleep(time.Until(next))
			f := make([]float32, frameSamples)
			for i := range f {
				f[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(n)/16000))
				n++
			}
			spk.WriteFrame(f)
			next = next.Add(60 * time.Millisecond)
		}
	}
	time.Sleep(1500 * time.Millisecond)
	dropped := spk.Stats().Dropped
	spk.Close()
	stopRec()

	got := soundPerBurst(s16ToFloat(recorded.Bytes()))
	t.Logf("som gravado por rajada (de 1980 ms): %v ms | descartados na fila: %d", got, dropped)
	if len(got) != len(pauses) {
		t.Fatalf("%d trechos com som, esperados %d (parec: %s; gst: %s)", len(got), len(pauses), stderr.String(), gstErr.String())
	}
	for i, ms := range got {
		if ms < 1900 {
			t.Errorf("rajada %d: só %d ms de som", i+1, ms)
		}
	}
}
