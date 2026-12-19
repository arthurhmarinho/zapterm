package wa

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	xdraw "golang.org/x/image/draw"

	"github.com/arthurhmarinho/zapterm/internal/paths"
	"github.com/arthurhmarinho/zapterm/packaging"
)

// badgedPhoto devolve uma cópia da foto com o ícone do zapterm no canto de
// baixo, guardada no cache. Se algo falhar, devolve a própria foto.
func badgedPhoto(photo string) string {
	dir, err := paths.AvatarDir()
	if err != nil {
		return photo
	}
	// O nome da foto muda quando ela muda, então serve de chave.
	out := filepath.Join(dir, "notif-"+strings.TrimSuffix(filepath.Base(photo), filepath.Ext(photo))+".png")
	if _, err := os.Stat(out); err == nil {
		return out
	}
	data, err := os.ReadFile(photo)
	if err != nil {
		return photo
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return photo
	}
	icon, err := png.Decode(bytes.NewReader(packaging.IconPNG))
	if err != nil {
		return photo
	}
	b := src.Bounds()
	img := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(img, img.Bounds(), src, b.Min, draw.Src)
	side := min(b.Dx(), b.Dy()) * 2 / 5
	at := image.Rect(b.Dx()-side, b.Dy()-side, b.Dx(), b.Dy())
	// Recorte em volta do selo, para ele não se misturar com a foto.
	gap := max(1, side/10)
	hole, o := roundMask(side+2*gap), at.Min.Sub(image.Pt(gap, gap))
	for y := range side + 2*gap {
		for x := range side + 2*gap {
			k := 255 - uint32(hole.AlphaAt(x, y).A)
			c := img.RGBAAt(o.X+x, o.Y+y)
			c.R, c.G, c.B, c.A = uint8(uint32(c.R)*k/255), uint8(uint32(c.G)*k/255), uint8(uint32(c.B)*k/255), uint8(uint32(c.A)*k/255)
			img.SetRGBA(o.X+x, o.Y+y, c) // fora da imagem não faz nada
		}
	}
	xdraw.CatmullRom.Scale(img, at, icon, icon.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil || paths.WriteAtomic(out, buf.Bytes()) != nil {
		return photo
	}
	return out
}
