package avatar

import "testing"

func TestFile(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	f := File("5584@s.whatsapp.net", "Samuel Souza")
	if f == "" {
		t.Fatal("avatar com iniciais não foi gerado")
	}
	if g := File("5584@s.whatsapp.net", "Samuel Souza"); g != f {
		t.Fatal("deveria reaproveitar o arquivo do cache")
	}
}

func TestInitials(t *testing.T) {
	for nome, want := range map[string]string{"Samuel Souza": "SS", "mãe": "M", "~ana b. lima": "AB", "🎉": "?"} {
		if got := Initials(nome); got != want {
			t.Errorf("%q: %q, queria %q", nome, got, want)
		}
	}
}
