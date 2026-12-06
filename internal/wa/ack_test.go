package wa

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// O handler só confirma a mensagem depois de ela estar no banco: se o INSERT
// falha, devolve false e o whatsmeow não manda o ack (o WhatsApp entrega de novo).
func TestHandlerRecusaMensagemQueNaoFoiGravada(t *testing.T) {
	d, _ := daemonComGrupo(t)
	if !d.onEventAck(evento("ok", de(grupoJID, ana), time.Now(), textoE2E("oi"))) {
		t.Fatal("gravou, mas o handler recusou")
	}
	if _, _, err := d.st.Message(grupoJID.String(), "ok"); err != nil {
		t.Fatalf("não gravou: %v", err)
	}
	d.st.Close() // daqui em diante todo INSERT falha
	if d.onEventAck(evento("perdida", de(grupoJID, ana), time.Now(), textoE2E("oi"))) {
		t.Fatal("o banco falhou e o handler confirmou a mensagem")
	}
}

// Eventos que não são mensagem seguem confirmados, e o que o banco recusa
// nunca vira "true" por engano num caminho que não grava.
func TestHandlerConfirmaOutrosEventos(t *testing.T) {
	d, _ := daemonComGrupo(t)
	if !d.onEventAck(&events.Disconnected{}) {
		t.Fatal("evento comum recusado")
	}
}

// O Run liga o ack síncrono e a reconexão inicial no cliente (o gancho de teste
// roda depois deles).
func TestRunLigaAckSincrono(t *testing.T) {
	ambienteDoDaemon(t)
	var ack, reconecta bool
	pronto := make(chan struct{})
	clientSetup = func(c *whatsmeow.Client) {
		ack, reconecta = c.SynchronousAck, c.InitialAutoReconnect
		// Sem rede de verdade: o proxy aponta para uma porta fechada.
		c.SetProxy(func(*http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:1") })
		close(pronto)
	}
	t.Cleanup(func() { clientSetup = nil })
	ctx, cancel := context.WithCancel(context.Background())
	fim := make(chan error, 1)
	go func() { fim <- Run(ctx, Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}) }()
	select {
	case <-pronto:
	case <-time.After(5 * time.Second):
		t.Fatal("o Run não criou o cliente")
	}
	cancel()
	<-fim
	if !ack || !reconecta {
		t.Fatalf("SynchronousAck=%v InitialAutoReconnect=%v", ack, reconecta)
	}
}
