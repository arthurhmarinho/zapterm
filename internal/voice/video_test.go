package voice

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeTestPNG(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDetectVideoCodecs(t *testing.T) {
	orig := hasGstPlugin
	t.Cleanup(func() {
		hasGstPlugin = orig
		resetCodecCache()
	})

	cases := []struct {
		name    string
		plugins map[string]bool
		wantEnc string
		wantDec string
	}{
		{
			name:    "prefere openh264",
			plugins: map[string]bool{"openh264enc": true, "x264enc": true, "openh264dec": true, "avdec_h264": true},
			wantEnc: "openh264enc",
			wantDec: "openh264dec",
		},
		{
			name:    "fallback x264 e avdec",
			plugins: map[string]bool{"x264enc": true, "avdec_h264": true},
			wantEnc: "x264enc",
			wantDec: "avdec_h264",
		},
		{
			name:    "nenhum",
			plugins: map[string]bool{},
			wantEnc: "",
			wantDec: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetCodecCache()
			hasGstPlugin = func(name string) bool { return tc.plugins[name] }
			enc, dec := VideoAvailable()
			if enc != tc.wantEnc || dec != tc.wantDec {
				t.Fatalf("VideoAvailable() = (%q, %q), esperado (%q, %q)", enc, dec, tc.wantEnc, tc.wantDec)
			}
			if DetectVideoEncoder() != tc.wantEnc || DetectVideoDecoder() != tc.wantDec {
				t.Fatalf("helpers de detecção divergiram")
			}
		})
	}
}

func TestAnnexBSplitter(t *testing.T) {
	var sp annexBSplitter

	// SPS (4-byte SC) + PPS (3-byte SC) + IDR (4-byte SC) + próximo frame (3-byte SC) + sentinela
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1e}
	pps := []byte{0x00, 0x00, 0x01, 0x68, 0xce, 0x3c, 0x80}
	idr := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21}
	pFrame := []byte{0x00, 0x00, 0x01, 0x41, 0x9a, 0x22}
	tail := []byte{0x00, 0x00, 0x00, 0x01, 0x09, 0x10}

	stream := append([]byte{}, sps...)
	stream = append(stream, pps...)
	stream = append(stream, idr...)
	stream = append(stream, pFrame...)
	stream = append(stream, tail...)

	var got [][]byte
	// Alimenta em pedaços pequenos para testar start codes partidos entre leituras.
	for i := 0; i < len(stream); i += 3 {
		end := min(i+3, len(stream))
		got = append(got, sp.feed(stream[i:end])...)
	}

	if len(got) != 2 {
		t.Fatalf("esperado 2 AUs, obteve %d", len(got))
	}
	wantAU1 := append(append(append([]byte{}, sps...), pps...), idr...)
	if !bytes.Equal(got[0], wantAU1) {
		t.Fatalf("AU 1 inesperada: %x != %x", got[0], wantAU1)
	}
	if !bytes.Equal(got[1], pFrame) {
		t.Fatalf("AU 2 inesperada: %x != %x", got[1], pFrame)
	}
}

func TestPNGExtractorAndRing(t *testing.T) {
	p1 := makeTestPNG(t, 16, 12, color.RGBA{255, 0, 0, 255})
	p2 := makeTestPNG(t, 20, 10, color.RGBA{0, 255, 0, 255})
	p3 := makeTestPNG(t, 8, 8, color.RGBA{0, 0, 255, 255})

	var ex pngExtractor
	stream := append(append(append([]byte("lixo"), p1...), p2...), p3...)
	var frames []pngFrame
	for i := 0; i < len(stream); i += 17 {
		end := min(i+17, len(stream))
		frames = append(frames, ex.feed(stream[i:end])...)
	}
	if len(frames) != 3 {
		t.Fatalf("esperado 3 PNGs, obteve %d", len(frames))
	}
	if frames[0].width != 16 || frames[0].height != 12 || !bytes.Equal(frames[0].data, p1) {
		t.Fatalf("frame 0 inválido: %dx%d", frames[0].width, frames[0].height)
	}
	if frames[1].width != 20 || frames[1].height != 10 || !bytes.Equal(frames[1].data, p2) {
		t.Fatalf("frame 1 inválido: %dx%d", frames[1].width, frames[1].height)
	}
	if frames[2].width != 8 || frames[2].height != 8 || !bytes.Equal(frames[2].data, p3) {
		t.Fatalf("frame 2 inválido: %dx%d", frames[2].width, frames[2].height)
	}

	// Testa VideoDecoder real lendo múltiplos PNGs concatenados no stdout.
	dir := t.TempDir()
	src := filepath.Join(dir, "frames.bin")
	if err := os.WriteFile(src, append(append([]byte{}, p1...), p2...), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	type seenFrame struct {
		path string
		w, h int
	}
	var seen []seenFrame
	done := make(chan struct{})
	d, err := NewVideoDecoder([]string{"sh", "-c", "cat " + src + "; sleep 60"}, dir, io.Discard, func(path string, w, h int) {
		mu.Lock()
		seen = append(seen, seenFrame{path: path, w: w, h: h})
		if len(seen) == 2 {
			close(done)
		}
		mu.Unlock()
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		d.Close()
		t.Fatalf("frames PNG não chegaram: %+v", seen)
	}

	mu.Lock()
	if filepath.Base(seen[0].path) != "frame-0.png" || filepath.Base(seen[1].path) != "frame-1.png" {
		t.Fatalf("ring inesperado: %+v", seen)
	}
	mu.Unlock()

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"frame-0.png", "frame-1.png"} {
		if _, err := os.Stat(filepath.Join(dir, slot)); !os.IsNotExist(err) {
			t.Fatalf("%s não foi removido no Close", slot)
		}
	}
}

func TestVideoCloseIdempotentAndWriteNonBlocking(t *testing.T) {
	cam, err := NewCamera([]string{"sleep", "60"}, io.Discard, nil, func() {
		t.Error("falha disparada num fechamento normal")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cam.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cam.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cam.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cam.Start(); err == nil {
		t.Fatal("Start depois de Close deveria falhar")
	}

	dir := t.TempDir()
	dec, err := NewVideoDecoder([]string{"sleep", "60"}, dir, io.Discard, nil, func() {
		t.Error("falha disparada num fechamento normal")
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0x01}, 4096)
	start := time.Now()
	for range 200 {
		if err := dec.WriteVideo(payload); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("WriteVideo bloqueou por %v", d)
	}
	closed := make(chan struct{})
	go func() {
		_ = dec.Close()
		_ = dec.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close do VideoDecoder travou com stdin cheio")
	}
}

func TestCameraAndDecoderArgv(t *testing.T) {
	open := strings.Join(CameraArgv("openh264enc"), " ")
	if !strings.Contains(open, "openh264enc complexity=low bitrate=600000 gop-size=30") {
		t.Fatalf("CameraArgv(openh264enc) inesperado: %s", open)
	}
	x264 := strings.Join(CameraArgv("x264enc"), " ")
	if !strings.Contains(x264, "x264enc tune=zerolatency speed-preset=ultrafast bitrate=600 key-int-max=30") {
		t.Fatalf("CameraArgv(x264enc) inesperado: %s", x264)
	}
	dec := strings.Join(VideoDecoderArgv("openh264dec"), " ")
	if !strings.Contains(dec, "h264parse ! openh264dec") || !strings.Contains(dec, "pngenc ! fdsink fd=1 sync=false") {
		t.Fatalf("VideoDecoderArgv inesperado: %s", dec)
	}
}
