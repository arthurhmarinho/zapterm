package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestMpvVideoCommand(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("ZAPTERM_AUDIO_NULL", "")

	cmd := mpvVideoCommand("/tmp/clip.mp4", true)
	want := []string{"mpv", "--no-config", "--keep-open=no", "--vo=kitty", "--vo-kitty-use-shm=yes", "--", "/tmp/clip.mp4"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("kitty local: got %v, want %v", cmd.Args, want)
	}

	t.Setenv("SSH_CONNECTION", "192.168.0.1 12345 192.168.0.2 22")
	cmd = mpvVideoCommand("/tmp/clip.mp4", true)
	if slices.Contains(cmd.Args, "--vo-kitty-use-shm=yes") {
		t.Fatalf("kitty SSH não deve usar shm: %v", cmd.Args)
	}
	if !slices.Contains(cmd.Args, "--vo=kitty") {
		t.Fatalf("kitty SSH deve usar --vo=kitty: %v", cmd.Args)
	}

	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("ZAPTERM_AUDIO_NULL", "1")
	cmd = mpvVideoCommand("/tmp/clip.mp4", false)
	want = []string{"mpv", "--no-config", "--keep-open=no", "--vo=tct", "--ao=null", "--", "/tmp/clip.mp4"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("tct sem áudio: got %v, want %v", cmd.Args, want)
	}
}

func TestInlineVideoCmd(t *testing.T) {
	oldVideo := cfg.Apps.Video
	defer func() { cfg.Apps.Video = oldVideo }()

	cfg.Apps.Video = ""
	for _, p := range []string{"/tmp/foto.png", "/tmp/doc.pdf", "/tmp/audio.ogg"} {
		if cmd := inlineVideoCmd(p, true); cmd != nil {
			t.Fatalf("não-vídeo %s deveria retornar nil, veio %v", p, cmd.Args)
		}
	}

	cfg.Apps.Video = "vlc"
	if cmd := inlineVideoCmd("/tmp/clip.mp4", true); cmd != nil {
		t.Fatalf("[apps] video configurado deveria retornar nil, veio %v", cmd.Args)
	}

	cfg.Apps.Video = ""
	if hasMPV() && (mpvHasKittyVO() || mpvHasTctVO()) {
		cmd := inlineVideoCmd("/tmp/clip.mp4", true)
		if cmd == nil {
			t.Fatalf("esperava comando mpv inline para .mp4")
		}
		if mpvHasKittyVO() && !slices.Contains(cmd.Args, "--vo=kitty") {
			t.Fatalf("esperava --vo=kitty: %v", cmd.Args)
		}
		if !mpvHasKittyVO() && !slices.Contains(cmd.Args, "--vo=tct") {
			t.Fatalf("esperava --vo=tct: %v", cmd.Args)
		}
	}
}

func TestVideoDoneMsgResetsImagesAndFlashesErr(t *testing.T) {
	m := newModel(nil)
	m.imgs = &images{
		enabled: true,
		placed:  map[string]*kimage{"a": {id: 7}},
	}
	res, cmd := m.Update(videoDoneMsg{err: errors.New("exit status 2")})
	got := res.(*model)
	if len(got.imgs.placed) != 0 {
		t.Fatalf("esperava imgs.placed vazio após reset, tem %d", len(got.imgs.placed))
	}
	if !strings.Contains(got.flash, "mpv: exit status 2") {
		t.Fatalf("flash inesperado: %q", got.flash)
	}
	if cmd == nil {
		t.Fatalf("esperava flush() não-nulo após reset com imagem transmitida")
	}
}
