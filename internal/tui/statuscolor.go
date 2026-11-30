package tui

import (
	"fmt"
	"image/color"
	"math"

	"charm.land/lipgloss/v2"
)

// statusContrast é o contraste mínimo do texto com o fundo (WCAG AA).
const statusContrast = 4.5

// statusColors traduz as cores de um status de texto. Sem fundo (0), vale o
// tema do terminal. O alfa é ignorado: o WhatsApp manda sempre opaco. Se a
// cor do texto não dá contraste, entra branco ou preto, o que der mais.
func statusColors(bgArgb, textArgb uint32) (bg, text color.Color, colored bool) {
	if bgArgb == 0 {
		return cDefault, cDefault, false
	}
	if textArgb == 0 {
		textArgb = 0xFFFFFFFF
	}
	if contrast(bgArgb, textArgb) < statusContrast {
		textArgb = 0xFFFFFFFF
		if contrast(bgArgb, 0xFF000000) > contrast(bgArgb, textArgb) {
			textArgb = 0xFF000000
		}
	}
	return hexColor(bgArgb), hexColor(textArgb), true
}

func hexColor(argb uint32) color.Color { return lipgloss.Color(fmt.Sprintf("#%06x", argb&0xFFFFFF)) }

// contrast é a razão de contraste da WCAG entre duas cores (1 a 21).
func contrast(a, b uint32) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(argb uint32) float64 {
	ch := func(v uint32) float64 {
		c := float64(v&0xFF) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(argb>>16) + 0.7152*ch(argb>>8) + 0.0722*ch(argb)
}
