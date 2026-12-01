package meowcaller

import (
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/voice"
)

// Teste do zapterm (ver VENDOR.md). Enquanto a chamada toca, a mídia já chega
// (o PR #43 começa a recebê-la na oferta). Sem sink, o buffer de playout guarda
// até 2 s e despeja tudo no primeiro quadro depois de atender, o que vira atraso
// na conversa. Com voice.Discard no lugar, não sobra nada acumulado.
func TestDiscardEvitaARajadaAoAtender(t *testing.T) {
	const ringing = 110 // quadros de 60 ms: 6,6 s tocando
	for _, c := range []struct {
		name      string
		whileRing AudioSink
		want      int // quadros entregues no primeiro Push depois de atender
	}{
		{"com Discard", voice.Discard{}, 1},
		{"sem sink", nil, 33},
	} {
		t.Run(c.name, func(t *testing.T) {
			call := &Call{}
			if c.whileRing != nil {
				call.Receive(c.whileRing)
			}
			playout := newAudioPlayoutBuffer()
			// Como no laço de mídia: o sink é lido de novo a cada quadro.
			push := func(i int) {
				_, sink := callPlayerSink(call)
				if _, err := playout.Push(uint32(i*FrameSamples), make([]float32, FrameSamples), sink); err != nil {
					t.Fatal(err)
				}
			}
			for i := range ringing {
				push(i)
			}
			speaker := &playoutTestSink{}
			call.Receive(speaker)
			push(ringing)
			if got := len(speaker.frames); got != c.want {
				t.Fatalf("o primeiro Push depois da troca entregou %d quadros, quer %d", got, c.want)
			}
			push(ringing + 1)
			if got := len(speaker.frames); got != c.want+1 {
				t.Fatalf("depois, um quadro por Push: %d, quer %d", got, c.want+1)
			}
		})
	}
}
