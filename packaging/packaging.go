// Package packaging embute o ícone do app, para quem instala só o binário
// (go install) também o ver nas notificações.
package packaging

import _ "embed"

//go:embed zapterm.svg
var Icon []byte

// IconPNG é o mesmo ícone em 128px (gerado do SVG), para compor imagens.
//
//go:embed zapterm.png
var IconPNG []byte
