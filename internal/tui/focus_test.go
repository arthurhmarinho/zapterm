package tui

import (
	"errors"
	"reflect"
	"testing"
)

func TestFocusCommands(t *testing.T) {
	env := func(pairs ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(pairs); i += 2 {
			m[pairs[i]] = pairs[i+1]
		}
		return func(k string) string { return m[k] }
	}
	bins := func(names ...string) func(string) (string, error) {
		set := map[string]bool{}
		for _, n := range names {
			set[n] = true
		}
		return func(n string) (string, error) {
			if set[n] {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("não achei")
		}
	}

	casos := []struct {
		nome string
		env  func(string) string
		look func(string) (string, error)
		want [][]string
	}{
		{
			"Sway",
			env("SWAYSOCK", "/run/user/1000/sway.sock"),
			bins("swaymsg"),
			[][]string{{"swaymsg", "-q", "[pid=4242] focus"}},
		},
		{
			"Hyprland",
			env("HYPRLAND_INSTANCE_SIGNATURE", "abc123"),
			bins("hyprctl"),
			[][]string{{"hyprctl", "dispatch", "focuswindow", "pid:4242"}},
		},
		{
			"i3",
			env("I3SOCK", "/run/user/1000/i3.sock"),
			bins("i3-msg"),
			[][]string{{"i3-msg", "-q", "[pid=4242] focus"}},
		},
		{
			"KDE Wayland",
			env("WAYLAND_DISPLAY", "wayland-0", "XDG_CURRENT_DESKTOP", "KDE"),
			bins("kdotool"),
			[][]string{{"kdotool", "search", "--pid", "4242", "windowactivate"}},
		},
		{
			"X11 xdotool",
			env("DISPLAY", ":0"),
			bins("xdotool"),
			[][]string{{"xdotool", "search", "--pid", "4242", "windowactivate"}},
		},
		{
			"sem ferramenta retorna vazio",
			env("SWAYSOCK", "/run/user/1000/sway.sock", "DISPLAY", ":0"),
			bins(),
			nil,
		},
		{
			"sem compositor nem DISPLAY retorna vazio",
			env(),
			bins("swaymsg", "hyprctl", "i3-msg", "kdotool", "xdotool"),
			nil,
		},
	}

	for _, c := range casos {
		got := focusCommands(4242, c.env, c.look)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.nome, got, c.want)
		}
	}
}
