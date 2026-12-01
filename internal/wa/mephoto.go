package wa

import (
	"context"
	"errors"
	"fmt"
	"os"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// setMyPhoto troca a sua foto do perfil pela imagem em path ("" tira). O
// pedido é o da foto de grupo sem alvo: o whatsmeow omite o target vazio, e
// aí vale para a sua conta.
func (d *Daemon) setMyPhoto(ctx context.Context, path string) error {
	id := d.cli.Store.ID
	if id == nil {
		return errors.New("não conectado")
	}
	var jpg []byte
	if path != "" {
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		if st.Size() > maxPhotoBytes {
			return errors.New("imagem grande demais")
		}
		if jpg, err = squareJPEG(path); err != nil {
			return err
		}
	}
	set := d.photoFn
	if set == nil {
		set = d.cli.SetGroupPhoto
	}
	if _, err := set(ctx, types.EmptyJID, jpg); err != nil {
		if errors.Is(err, whatsmeow.ErrInvalidImageFormat) {
			return errors.New("o WhatsApp não aceitou essa imagem")
		}
		return fmt.Errorf("trocando a foto: %w", err)
	}
	d.forgetAvatar(ctx, id.ToNonAD(), jpg == nil)
	return nil
}

const maxPhotoBytes = 30 << 20
