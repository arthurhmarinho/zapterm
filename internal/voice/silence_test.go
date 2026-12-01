package voice

import (
	"io"
	"testing"
	"time"
)

func TestSilenceIsNotCounted(t *testing.T) {
	s, err := NewSpeaker(sinkSpk, io.Discard, func() { t.Error("silêncio disparou o primeiro quadro") }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	time.Sleep(500 * time.Millisecond) // desde a abertura, sem nenhum quadro
	st := s.Stats()
	if st.Filled < 4 || st.Filled > 8 {
		t.Fatalf("silêncios em 500 ms: %d", st.Filled)
	}
	if st.Frames != 0 || st.MaxRMS != 0 || st.MaxQueue != 0 || st.Dropped != 0 || !st.FirstAt.IsZero() {
		t.Fatalf("silêncio contou como áudio recebido: %+v", st)
	}
}

func TestQueueMax(t *testing.T) {
	s, err := NewSpeaker(stuckSpk, io.Discard, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		s.WriteFrame(make([]float32, frameSamples))
	}
	s.Close()
	if st := s.Stats(); st.MaxQueue != speakerQueueLen {
		t.Fatalf("fila máxima %d", st.MaxQueue)
	}
}

func TestCloseDuringPauseIsImmediate(t *testing.T) {
	for name, argv := range map[string][]string{
		"leitor ativo":           sinkSpk,
		"pipe cheio de silêncio": stuckSpk,
	} {
		t.Run(name, func(t *testing.T) {
			s, err := NewSpeaker(argv, io.Discard, nil, func() { t.Error("falha avisada num fechamento normal") })
			if err != nil {
				t.Fatal(err)
			}
			p := s.p
			time.Sleep(500 * time.Millisecond) // o pipe de 4 KiB enche em 3 quadros
			start := time.Now()
			s.Close()
			if d := time.Since(start); d > 500*time.Millisecond {
				t.Fatalf("Close levou %v", d)
			}
			select {
			case <-s.exited:
			default:
				t.Fatal("a goroutine play continua viva")
			}
			assertGone(t, p)
		})
	}
}

func TestProcessDeathDuringPauseIsReported(t *testing.T) {
	failed := make(chan struct{})
	s, err := NewSpeaker([]string{"sleep", "0.3"}, io.Discard, nil, func() { close(failed) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case <-failed:
	case <-time.After(3 * time.Second):
		t.Fatal("a morte do processo não foi avisada")
	}
}
