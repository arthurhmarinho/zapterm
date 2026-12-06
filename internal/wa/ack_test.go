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
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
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

// Encerrar o daemon no meio de um envio: o pedido termina antes de a conexão
// cair, e o que chega depois é recusado.
func TestEncerrarEsperaOEnvioEmAndamento(t *testing.T) {
	d, cli := daemonComGrupo(t)
	d.onMessage(context.Background(), evento("dela", de(grupoJID, ana), time.Now(), textoE2E("olá")), false)
	comecou := make(chan struct{})
	solta := make(chan struct{})
	d.sendFn = func(context.Context, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error) {
		close(comecou)
		<-solta
		return whatsmeow.SendResponse{ID: "saiu", Timestamp: time.Now()}, nil
	}
	envio := make(chan error, 1)
	go func() {
		envio <- cli.Call(ipc.Request{Op: ipc.OpSend, Chat: grupoJID.String(), Text: "oi"}, nil)
	}()
	select {
	case <-comecou:
	case err := <-envio:
		t.Fatalf("o envio acabou antes de começar: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("o envio não chegou ao sendFn")
	}
	acabou := make(chan struct{})
	go func() { d.drainRequests(); close(acabou) }()
	select {
	case <-acabou:
		t.Fatal("o encerramento não esperou o envio")
	case <-time.After(150 * time.Millisecond):
	}
	close(solta)
	if err := <-envio; err != nil {
		t.Fatalf("envio cortado: %v", err)
	}
	select {
	case <-acabou:
	case <-time.After(2 * time.Second):
		t.Fatal("o encerramento não terminou")
	}
	if m, _, err := d.st.Message(grupoJID.String(), "saiu"); err != nil || m.Text != "oi" {
		t.Fatalf("o envio não ficou gravado: %+v %v", m, err)
	}
}
