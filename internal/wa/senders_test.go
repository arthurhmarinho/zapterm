package wa

import (
	"context"
	"os"
	"testing"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// A sua mensagem também mostra a mídia em cache e o nome de quem ela cita.
func TestSuaMensagemTemMidiaECitacao(t *testing.T) {
	d, _ := daemonQueAnota(t)
	base, err := mediaBase("minha")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base+".jpg", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	one := []ipc.Message{{ID: "minha", Chat: anaJID, FromMe: true, Kind: "image", Text: "[imagem]",
		Quote: &ipc.Quote{ID: "q", Sender: anaJID}}}
	d.fillSenders(context.Background(), one)
	if m := one[0]; m.SenderName != "você" || m.Media == nil || m.Quote.SenderName != "+5511900000001" {
		t.Fatalf("%+v %+v", m, m.Quote)
	}
}
