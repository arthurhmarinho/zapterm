package wa

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// recusa imita o erro do SendAppState: o código só vem no texto.
func recusa(code int) error {
	return fmt.Errorf(`%w (regular_low): <error code="%d" text="x"/>`, whatsmeow.ErrAppStateUpdate, code)
}

func TestErroDeAppState(t *testing.T) {
	lthash := fmt.Errorf("failed to verify patch v630: %w", appstate.ErrMismatchingLTHash)
	for _, c := range []struct {
		nome     string
		err      error
		conflito bool
	}{
		{"sem erro", nil, false},
		{"409", recusa(409), true},
		{"409 que ainda falhou ao aplicar", fmt.Errorf("%w (also: %w)", recusa(409), lthash), true},
		{"LTHash embrulhado", lthash, true},
		{"MAC do patch", fmt.Errorf("x: %w", appstate.ErrMismatchingPatchMAC), true},
		{"outro código", recusa(400), false},
		{"409 de outra coisa", errors.New(`<error code="409"/>`), false},
		{"chave ausente", appstate.ErrKeyNotFound, false},
	} {
		if got := appStateConflict(c.err); got != c.conflito {
			t.Errorf("%s: conflito = %v", c.nome, got)
		}
	}
	if corruptAppState(recusa(409)) {
		t.Error("409 sozinho não diz que o estado local está corrompido")
	}
}

func TestIntervaloEntrePedidos(t *testing.T) {
	var r recoveries
	agora := time.Now()
	low, high := appstate.WAPatchRegularLow, appstate.WAPatchRegularHigh
	if !r.start(low, agora) {
		t.Fatal("o primeiro pedido deve sair")
	}
	if r.start(low, agora.Add(2*recoveryInterval)) {
		t.Fatal("dois pedidos saindo ao mesmo tempo")
	}
	if !r.start(high, agora) {
		t.Fatal("o limite é por coleção")
	}
	r.sent(low, nil)
	if r.start(low, agora.Add(recoveryInterval-time.Second)) {
		t.Fatal("pedido antes do intervalo")
	}
	if !r.start(low, agora.Add(recoveryInterval)) {
		t.Fatal("passado o intervalo, pode pedir de novo")
	}
	r.sent(low, errors.New("sem rede"))
	if !r.start(low, agora.Add(recoveryInterval+time.Second)) {
		t.Fatal("pedido que não saiu não conta para o intervalo")
	}
}

func TestEsperaDaCopia(t *testing.T) {
	var r recoveries
	low := appstate.WAPatchRegularLow
	ctx := context.Background()

	chegou := r.arrival(low)
	r.recovered(appstate.WAPatchRegularHigh)
	if awaitRecovery(ctx, chegou, 10*time.Millisecond) {
		t.Fatal("acordou com a cópia de outra coleção, ou sem cópia")
	}
	go r.recovered(low)
	if !awaitRecovery(ctx, chegou, 5*time.Second) {
		t.Fatal("não acordou com a cópia")
	}
	if !awaitRecovery(ctx, chegou, -time.Second) {
		t.Fatal("cópia que já chegou vale mesmo sem prazo")
	}
	cancelado, cancel := context.WithCancel(ctx)
	cancel()
	if awaitRecovery(cancelado, r.arrival(low), time.Hour) {
		t.Fatal("a cópia anterior não vale para a próxima espera")
	}
	r.recovered(low)
	r.recovered(low) // sem ninguém esperando: não pode fechar duas vezes
}

func TestEventosLigadosEnquantoAlguemPrecisa(t *testing.T) {
	var r recoveries
	var ligado bool
	carga := r.holdEvents(&ligado)
	copia := r.holdEvents(&ligado)
	carga()
	if !ligado {
		t.Fatal("o fim da carga desligou os eventos da recuperação")
	}
	copia()
	if ligado {
		t.Fatal("ninguém mais precisa dos eventos")
	}
}

func TestColecaoRecuperadaDispensaCargaCompleta(t *testing.T) {
	d, _ := daemonPareado(t)
	low := appstate.WAPatchRegularLow
	d.onAppStateSyncComplete(&events.AppStateSyncComplete{Name: low})
	if !d.needsFullSync(low) {
		t.Fatal("carga completa comum não dispensa a próxima")
	}
	d.onAppStateSyncComplete(&events.AppStateSyncComplete{Name: low, Recovery: true})
	if d.needsFullSync(low) {
		t.Fatal("a carga completa apagaria o estado recuperado")
	}
	if !d.needsFullSync(appstate.WAPatchRegularHigh) {
		t.Fatal("a marca é por coleção")
	}
	outro := types.NewADJID("5511900000000", 0, 8)
	d.cli.Store.ID = &outro
	if !d.needsFullSync(low) {
		t.Fatal("pareado de novo, a carga completa volta a valer")
	}
}

func TestEnvioEsperaACopia(t *testing.T) {
	patch := appstate.PatchInfo{Type: appstate.WAPatchRegularLow}
	novo := func(respostas ...error) (*Daemon, *int) {
		envios := 0
		d := &Daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), cli: &whatsmeow.Client{}}
		d.appStateFn = func(context.Context, appstate.PatchInfo) error {
			envios++
			return respostas[min(envios, len(respostas))-1]
		}
		d.recoveryFn = func(_ context.Context, name appstate.WAPatchName) error {
			d.recovery.recovered(name) // o celular responde na hora
			return nil
		}
		return d, &envios
	}

	d, envios := novo(recusa(409), nil)
	if err := d.sendAppState(context.Background(), patch); err != nil || *envios != 2 {
		t.Fatalf("com a cópia, o reenvio deve passar: %v, %d envios", err, *envios)
	}
	d, envios = novo(recusa(409))
	if err := d.sendAppState(context.Background(), patch); !errors.Is(err, errAppStateStale) || *envios != 2 {
		t.Fatalf("só um reenvio: %v, %d envios", err, *envios)
	}
	d, envios = novo(recusa(409))
	d.recoveryFn = func(context.Context, appstate.WAPatchName) error { return nil } // celular desligado
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := d.sendAppState(ctx, patch); !errors.Is(err, errAppStateStale) || *envios != 1 {
		t.Fatalf("sem a cópia: %v, %d envios", err, *envios)
	}
	d, envios = novo(recusa(400))
	if err := d.sendAppState(context.Background(), patch); !errors.Is(err, errAppStateRefused) || *envios != 1 {
		t.Fatalf("outra recusa: %v, %d envios", err, *envios)
	}
}
