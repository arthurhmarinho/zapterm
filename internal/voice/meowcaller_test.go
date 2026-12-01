package voice_test

import (
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/voice"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller"
)

// O pacote não importa a meowcaller; é aqui que se confere o encaixe.
var (
	_ meowcaller.AudioSource = (*voice.Mic)(nil)
	_ meowcaller.AudioSink   = (*voice.Speaker)(nil)
	_ meowcaller.AudioSink   = voice.Discard{}
)

func TestQuadroDoMesmoTamanhoDaBiblioteca(t *testing.T) {
	m := voice.NewMic(nil, nil, nil) // sem Start: não abre nada
	f, err := m.ReadFrame()
	if err != nil || len(f) != meowcaller.FrameSamples {
		t.Fatalf("quadro com %d amostras (%v), a biblioteca usa %d", len(f), err, meowcaller.FrameSamples)
	}
}
