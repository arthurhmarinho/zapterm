package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

func TestRenderAudioStickerBubble(t *testing.T) {
	msg := ipc.Message{
		ID:     "stk1",
		Chat:   "c@s.whatsapp.net",
		Kind:   "sticker",
		Text:   "[figurinha com áudio]",
		HasRaw: true,
		Media:  &ipc.Media{Path: "/tmp/s.webp", AudioPath: "/tmp/s.audio.ogg"},
	}

	origIcons := icons
	defer func() { icons = origIcons }()

	for name, set := range map[string]iconSet{
		"nerd":  origIcons,
		"plain": plainIcons,
	} {
		icons = set
		muted := msgRenderer{w: 60}.bubble(msg, 40, false, false)
		if !strings.Contains(muted, set.soundOff) || !strings.Contains(muted, "som") {
			t.Errorf("%s muda: esperava %q som, veio:\n%s", name, set.soundOff, muted)
		}
		playing := msgRenderer{w: 60, playID: "stk1"}.bubble(msg, 40, false, false)
		if !strings.Contains(playing, set.soundOn) || !strings.Contains(playing, "tocando") {
			t.Errorf("%s tocando: esperava %q tocando, veio:\n%s", name, set.soundOn, playing)
		}
	}

	icons = plainIcons
	notDownloaded := ipc.Message{
		ID:     "stk2",
		Kind:   "sticker",
		Text:   "[figurinha com áudio]",
		HasRaw: true,
	}
	b := msgRenderer{w: 60}.bubble(notDownloaded, 40, false, false)
	if !strings.Contains(b, plainIcons.soundOff) || !strings.Contains(b, "ctrl+o") {
		t.Errorf("não baixada: esperava ícone mudo + ctrl+o, veio:\n%s", b)
	}
}

func TestAudioStickerSingleClickToggle(t *testing.T) {
	t.Setenv("ZAPTERM_AUDIO_NULL", "1")
	dir := t.TempDir()
	audioPath := filepath.Join(dir, "s.audio.ogg")
	if err := os.WriteFile(audioPath, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := newModel(nil)
	m.w, m.h = 100, 30
	m.active = "c@s.whatsapp.net"
	m.activeChat = ipc.Chat{JID: m.active, Name: "Ana"}
	m.focus = paneList // mesmo fora do chat, clique no ícone alterna na hora
	m.msgs = []ipc.Message{
		{
			ID:     "stk1",
			Chat:   m.active,
			Kind:   "sticker",
			Text:   "[figurinha com áudio]",
			HasRaw: true,
			Media:  &ipc.Media{Path: filepath.Join(dir, "s.webp"), AudioPath: audioPath},
		},
	}
	m.msgSel = -1
	m.layout()
	m.refreshMessages(false)

	g := m.geom()
	sp := m.spans[0]
	// Linha do controle de som: duas linhas acima da borda inferior.
	audioLine := sp[1] - 2
	clickY := g.vpY + audioLine - m.vp.YOffset()
	clickX := g.chatX + 5

	// Primeiro clique deve desmutar/iniciar o áudio imediatamente.
	_ = m.onClick(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft})
	if m.sel() != 0 {
		t.Fatalf("esperava selecionar mensagem 0, sel=%d", m.sel())
	}
	if m.play != nil {
		m.stopPlay()
	}
	// Simula playback ativo e verifica que o próximo clique único para o áudio.
	dummy := exec.Command("sleep", "5")
	wait, err := startOwned(dummy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wait() })
	m.play = &playback{id: "stk1", chat: m.active, cmd: dummy, isSticker: true}
	m.onClick(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft})
	if m.play != nil {
		t.Fatalf("esperava que clique no ícone de som parasse a figurinha")
	}
}

func TestAudioStickerPlayDoneDoesNotAutoAdvance(t *testing.T) {
	m := newModel(nil)
	m.active = "c@s.whatsapp.net"
	m.msgs = []ipc.Message{
		{
			ID:    "stk1",
			Chat:  m.active,
			Kind:  "sticker",
			Text:  "[figurinha com áudio]",
			Media: &ipc.Media{Path: "/tmp/s.webp", AudioPath: "/tmp/s.audio.ogg"},
		},
		{
			ID:     "aud1",
			Chat:   m.active,
			Kind:   "audio",
			Text:   "[áudio 0:05]",
			HasRaw: true,
			Media:  &ipc.Media{Path: "/tmp/a.ogg"},
		},
	}
	m.play = &playback{id: "stk1", chat: m.active, isSticker: true}

	cmd, handled := m.onAudioMsg(playDoneMsg{id: "stk1"})
	if !handled {
		t.Fatalf("playDoneMsg não foi tratado")
	}
	if m.play != nil {
		t.Fatalf("esperava m.play == nil após fim da figurinha com áudio")
	}
	if cmd != nil {
		t.Fatalf("figurinha com áudio não deve emendar o próximo áudio da conversa, cmd != nil")
	}
}
