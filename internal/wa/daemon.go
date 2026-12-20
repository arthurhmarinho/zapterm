// Package wa liga o whatsmeow ao banco do zapterm e ao socket da TUI.
package wa

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/arthurhmarinho/zapterm/internal/buildinfo"
	"github.com/arthurhmarinho/zapterm/internal/config"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
	"github.com/arthurhmarinho/zapterm/internal/store"
)

type Options struct {
	Log *slog.Logger
	// QROut recebe o QR code quando não há sessão (zapterm login). nil =
	// o daemon em segundo plano entra no modo "pairing": publica o QR no
	// status e a TUI mostra a tela de login.
	QROut io.Writer
	// Phone: parear pelo código de 8 letras (WhatsApp → Aparelhos
	// conectados → Conectar com número de telefone) em vez do QR.
	Phone string
}

type Daemon struct {
	log *slog.Logger
	cli *whatsmeow.Client
	st  *store.Store
	srv *ipc.Server

	mu       sync.Mutex
	status   ipc.Status
	pairNote string             // aviso fixo da tela de login (ex.: desconectado pelo celular)
	stop     context.CancelFunc // encerra o Run (desconectar)
	runCtx   context.Context    // vale enquanto o Run durar; nil nos testes

	groupNameFetch sync.Map // jid -> struct{}: evita buscar o mesmo grupo duas vezes
	notif          *notifier
	avatars        *avatars
	desk           *desktop // servidor de notificações (D-Bus); nil sem sessão gráfica
	cfg            config.Config

	// Trocam a rede nos testes; nil = o whatsmeow.
	sendFn     func(context.Context, types.JID, *waE2E.Message) (whatsmeow.SendResponse, error)
	uploadFn   func(context.Context, []byte, whatsmeow.MediaType) (whatsmeow.UploadResponse, error)
	audienceFn func(context.Context) ([]types.StatusPrivacy, error)
	photoFn    func(context.Context, types.JID, []byte) (string, error)
	showFn     func(chat, title, body, icon string, replaces uint32, extra ...string) (uint32, error)
	rejectFn   func(ctx context.Context, from types.JID, callID string) error // o RejectCall falso dos testes

	groupInfoFn func(context.Context, types.JID) (*types.GroupInfo, error)
	decReactFn  func(context.Context, *events.Message) (*waE2E.ReactionMessage, error)
	decSecretFn func(context.Context, *events.Message) (*waE2E.Message, error)
	appStateFn  func(context.Context, appstate.PatchInfo) error
	recoveryFn  func(context.Context, appstate.WAPatchName) error // o pedido de cópia ao celular

	recovery recoveries // cópias do app state pedidas ao celular (appstaterecovery.go)

	callAudioFn   func(onFail func(string)) (callMic, callSpeaker, error)                                  // o áudio falso dos testes
	callCameraFn  func(onAU func([]byte) error, onFail func(string)) (callCamera, error)                   // a câmera falsa dos testes
	callDecoderFn func(onFrame func(path string, w, h int), onFail func(string)) (callVideoDecoder, error) // o decoder falso dos testes
	// dialCall liga para alguém; nil = ligar desligado.
	dialCall func(ctx context.Context, target string, video bool) (callHandle, string, error)

	flying flights // envios em andamento, pelo ID (once.go)

	changeMu  sync.Mutex                  // mudanças recebidas (authorize.go)
	adminWait map[string][]waitingRemoval // remoções à espera de saber quem é admin

	namesMu      sync.Mutex
	namesPending map[types.JID]bool // nomes a avisar (junta as rajadas)
	namesTimer   *time.Timer

	statusMu    sync.Mutex
	statusTimer *time.Timer // EvStatuses esperando juntar a rajada

	commMu      sync.Mutex
	commStarted bool // a busca das comunidades já foi feita (ou está em andamento)

	connectFn       func() error // nil = d.cli.Connect (reconnect.go)
	connMu          sync.Mutex
	connTimer       *time.Timer // próxima tentativa de conectar
	connTries       int         // falhas seguidas (o espaço entre tentativas cresce)
	connDone        bool        // o Run acabou: não agenda mais
	noAutoReconnect bool        // evento terminal/manual: watchdog e ConnectFailure não reconectam

	sync syncState // progresso de sync offline e histórico (sync.go)
}

// clientSetup é o gancho dos testes para trocar a rede do cliente logo depois de
// criado (por exemplo, apontar o websocket para uma porta fechada).
var clientSetup func(*whatsmeow.Client)

// socketWatchInterval controla com que frequência o daemon verifica se o socket
// continua no disco. Variável de pacote para ser reduzida nos testes.
var socketWatchInterval = 2 * time.Second

// Run sobe o daemon e só volta quando ctx for cancelado ou algo fatal ocorrer.
func Run(ctx context.Context, opt Options) error {
	log := opt.Log
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	sessPath, err := paths.SessionDB()
	if err != nil {
		return err
	}
	// Dois daemons no mesmo banco se atropelam; o lock vale enquanto o Run durar
	// (o sistema solta quando o processo morre, mesmo à força).
	lock, err := lockDaemon()
	if err != nil {
		return err
	}
	defer lock.Close()
	container, err := sqlstore.New(ctx, "sqlite",
		"file:"+sessPath+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", waLogger{log.With("mod", "whatsmeow")})
	if err != nil {
		return fmt.Errorf("abrindo sessão: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return err
	}
	// Sem sessão e sem terminal para o QR: sobe assim mesmo, em modo de
	// pareamento. As TUIs leem o banco e fazem o login pela própria tela.
	pairingMode := device.ID == nil && opt.QROut == nil
	// O aviso de "desconectado pelo celular" vale só para a próxima tela de
	// login: lido (e apagado) aqui, vai para ela ou se perde.
	staleNote := takeLoggedOutNote()

	msgPath, err := paths.MessagesDB()
	if err != nil {
		return err
	}
	st, err := store.Open(msgPath)
	if err != nil {
		return err
	}
	defer st.Close()

	state := "connecting"
	if pairingMode {
		state = "pairing"
	}
	d := &Daemon{log: log, st: st, status: ipc.Status{State: state}, notif: newNotifier()}
	d.avatars = newAvatars(waPhotos{d})
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		log.Warn("config", "err", cfgErr) // vale o que deu para ler; o resto, padrão
	}
	d.cfg = cfg
	d.stop = stop
	d.runCtx = ctx
	d.cli = whatsmeow.NewClient(device, waLogger{log.With("mod", "whatsmeow")})
	// Sem rede ao subir, o whatsmeow segue tentando em segundo plano em vez de
	// devolver o erro (o daemon não pode morrer por causa disso).
	d.cli.InitialAutoReconnect = true
	// O ack da mensagem só sai depois do handler: se o banco falhar, o handler
	// devolve false, o ack não vai e o WhatsApp entrega a mensagem de novo. Por
	// isso o handler é síncrono e nada lento (rede, notificação) pode ficar nele.
	d.cli.SynchronousAck = true
	d.cli.AddEventHandlerWithSuccessStatus(d.onEventAck)
	if clientSetup != nil {
		clientSetup(d.cli)
	}
	// Depois de onEvent: a chamada já está registrada quando a biblioteca a
	// entrega. E antes de conectar, como ela exige.
	d.enableCalls()
	if device.ID != nil {
		d.claimOwner(device.ID.User)
		// A TUI precisa saber a conta (rascunhos, outbox) mesmo sem rede.
		d.status.Me, d.status.Name = device.ID.ToNonAD().String(), device.PushName
	}

	// O socket sobe antes de conectar: assim a TUI já lista o que está no
	// banco enquanto o WhatsApp ainda negocia.
	d.srv, err = ipc.Listen(paths.Socket(), d.handle, log)
	if err != nil {
		return err
	}
	defer d.srv.Close()
	if desk, err := newDesktop(d.openFromNotification, d.replyFromNotification); err != nil {
		log.Warn("notificações desligadas: sem D-Bus da sessão", "err", err)
	} else {
		desk.onAction = d.actionFromNotification
		d.desk = desk
	}
	d.srv.OnClose = func(conn uint64) {
		d.notif.setViewing(conn, "")
		d.syncAvailability()
		d.hangupFrom(conn) // quem atendeu sumiu: ninguém mais desligaria
	}
	go func() {
		if err := d.srv.Serve(); err != nil {
			log.Error("socket", "err", err)
		}
	}()
	d.goSafe("socket-watch", func() { d.watchSocket(ctx) })

	if n, err := pruneMediaCache(); err != nil {
		log.Warn("limpando cache de mídia", "err", err)
	} else if n > 0 {
		log.Info("cache de mídia limpo", "arquivos", n)
	}
	if n, err := pruneTemp(time.Now()); err != nil {
		log.Warn("limpando temporários antigos", "err", err)
	} else if n > 0 {
		log.Info("temporários antigos apagados", "arquivos", n)
	}
	if n, err := pruneAvatars(time.Now()); err != nil {
		log.Warn("limpando fotos de perfil", "err", err)
	} else if n > 0 {
		log.Info("fotos de perfil antigas apagadas", "arquivos", n)
	}

	switch {
	case pairingMode:
		d.pairNote = staleNote
		d.setPair("", "", d.pairNote)
		d.goSafe("barra", d.clearUnreadWidget) // a barra não mostra não lidas de uma sessão que saiu
		d.goSafe("pareamento", func() { d.pairLoop(ctx) })
	case device.ID == nil:
		if err := d.pair(ctx, opt.QROut, opt.Phone); err != nil {
			return err
		}
	default:
		d.connect()
	}
	defer d.stopConnecting()
	defer d.clearSyncState()
	defer d.cli.Disconnect()
	defer d.hangupAll() // antes de desconectar, para o aviso de fim sair
	if d.paired() {
		d.goSafe("mudanças pendentes", func() { d.resumeChanges(ctx) })
	}
	d.goSafe("limpeza", func() { d.purgeLoop(ctx) })

	<-ctx.Done()
	d.drainRequests()
	return nil
}

// watchSocket encerra o daemon se o arquivo do socket desaparecer ou for
// substituído (por exemplo, limpeza de /run/user/<uid> ao encerrar a sessão),
// evitando que o processo sobreviva segurando daemon.lock sem socket.
func (d *Daemon) watchSocket(ctx context.Context) {
	ticker := time.NewTicker(socketWatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !d.srv.SocketAlive() {
				d.log.Warn("socket removido; encerrando daemon")
				d.stop()
				return
			}
		}
	}
}

// baseCtx é o contexto de onde saem os pedidos longos: acaba com o Run.
func (d *Daemon) baseCtx() context.Context {
	if d.runCtx != nil {
		return d.runCtx
	}
	return context.Background()
}

// shutdownWait: quanto o encerramento espera os pedidos em andamento.
var shutdownWait = 10 * time.Second

// drainRequests recusa pedidos novos e espera os que estão no meio (um envio
// não pode ser cortado pela desconexão, que vem logo depois, nos defer do Run).
func (d *Daemon) drainRequests() {
	if !d.srv.Shutdown(shutdownWait) {
		d.log.Warn("encerrando com pedidos ainda em andamento", "esperou", shutdownWait)
	}
}

func (d *Daemon) pair(ctx context.Context, out io.Writer, phone string) error {
	qrs, err := d.cli.GetQRChannel(ctx)
	if err != nil {
		return err
	}
	if err := d.cli.Connect(); err != nil {
		return fmt.Errorf("conectando: %w", err)
	}
	asked := false
	for item := range qrs {
		switch item.Event {
		case whatsmeow.QRChannelEventCode:
			if phone != "" {
				// O código só pode ser pedido depois do primeiro QR.
				if asked {
					continue
				}
				asked = true
				code, err := d.cli.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
				if err != nil {
					return fmt.Errorf("pedindo o código: %w", err)
				}
				fmt.Fprintln(out, "\nNo celular: WhatsApp → Aparelhos conectados → Conectar um aparelho →")
				fmt.Fprintln(out, "\"Conectar com número de telefone\" e digite o código:")
				fmt.Fprintf(out, "\n    %s\n\n", code)
				continue
			}
			fmt.Fprintln(out, "\nNo celular: WhatsApp → Aparelhos conectados → Conectar um aparelho")
			qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, out)
		case whatsmeow.QRChannelSuccess.Event:
			fmt.Fprintln(out, "\nPareado. O histórico vai chegar nos próximos minutos;")
			fmt.Fprintln(out, "deixe este processo rodando até o log dizer que a sincronização terminou.")
			return nil
		default:
			return fmt.Errorf("pareamento falhou: %s", item.Event)
		}
	}
	return errors.New("pareamento cancelado")
}

func (d *Daemon) setStatus(state string) {
	d.mu.Lock()
	d.status.State = state
	if state != "pairing" {
		d.status.Pair = nil
	}
	if state == "online" {
		d.status.Note = ""
	}
	if id := d.cli.Store.ID; id != nil {
		d.status.Me = id.ToNonAD().String()
		d.status.Name = d.cli.Store.PushName
	}
	s := d.status
	d.mu.Unlock()
	d.log.Info("status", "state", state)
	d.srv.Broadcast(ipc.EvStatus, s)
}

// ---------- eventos do WhatsApp ----------

// onEventAck é o handler registrado no whatsmeow: false só quando uma mensagem
// recebida não pôde ser gravada.
func (d *Daemon) onEventAck(evt any) bool {
	if e, ok := evt.(*events.Message); ok {
		return d.onMessage(context.Background(), e, true)
	}
	d.onEvent(evt)
	return true
}

func (d *Daemon) onEvent(evt any) {
	ctx := context.Background()
	switch e := evt.(type) {
	case *events.Connected:
		d.resetReconnect()
		d.setStatus("online")
		d.goSafe("não lidas", func() { d.pushUnread(true) }) // o widget pode ter subido antes do daemon
		d.refreshAppState()
		d.syncCommunities()
		// Reconectou: o servidor esqueceu a presença; manda de novo.
		availMu.Lock()
		availSent = nil
		availMu.Unlock()
		d.goSafe("presença", d.syncAvailability)
		d.goSafe("bloqueados", d.loadBlocklist)
	case *events.PairSuccess:
		d.claimOwner(e.ID.User)
	case *events.Disconnected:
		d.clearSyncState()
		if d.paired() { // no pareamento o QR expira e o socket cai: segue "pairing"
			d.setStatus("offline")
			d.scheduleDisconnectWatchdog()
		}
	case *events.StreamReplaced:
		d.log.Warn("outra instância conectou com a mesma sessão")
		d.disableAutoReconnect()
		d.setNote(replacedNote)
	case *events.ConnectFailure:
		d.log.Error("o WhatsApp recusou a conexão", "motivo", int(e.Reason), "msg", e.Message)
		d.setNote(connectFailureNote(e))
		if retryableConnectFailure(e.Reason) {
			d.connectLater(connectRetryBase)
		} else {
			d.disableAutoReconnect()
		}
	case *events.KeepAliveTimeout:
		// O whatsmeow reconecta sozinho; até lá a conexão está duvidosa.
		if d.paired() {
			d.setStatus("connecting")
		}
	case *events.KeepAliveRestored:
		if d.paired() {
			d.setStatus("online")
		}
	case *events.LoggedOut:
		d.disableAutoReconnect()
		d.goSafe("sessão encerrada", func() { d.onLoggedOut(e) }) // espera o whatsmeow apagar a sessão e encerra o daemon
	case *events.Message:
		d.onMessage(ctx, e, true)
	case *events.HistorySync:
		d.onHistory(ctx, e)
	case *events.UndecryptableMessage:
		d.onUndecryptable(ctx, e)
	case *events.GroupInfo:
		d.onGroupInfo(ctx, e)
	case *events.JoinedGroup:
		d.onJoinedGroup(ctx, e)
	case *events.NewsletterJoin:
		d.onNewsletterJoin(e)
	case *events.NewsletterLeave:
		d.onNewsletterLeave(e)
	case *events.NewsletterMuteChange:
		d.onNewsletterMute(e)
	case *events.Contact:
		d.nameChanged(ctx, e.JID)
	case *events.PushName:
		d.nameChanged(ctx, e.JID, e.JIDAlt)
	case *events.BusinessName:
		d.nameChanged(ctx, e.JID)
	case *events.PushNameSetting:
		d.onPushNameSetting(e)
	case *events.PrivacySettings:
		d.srv.Broadcast(ipc.EvMe, nil)
	case *events.TemporaryBan:
		d.log.Error("número bloqueado por um tempo", "code", e.Code, "expira", e.Expire)
		d.disableAutoReconnect()
		d.setNote(banNote(e))
		// O whatsmeow não reconecta depois do bloqueio: volta quando ele acabar
		// (mais um pouco, para os aparelhos não voltarem todos no mesmo segundo).
		d.connectLater(e.Expire + banJitter())
	case *events.ClientOutdated:
		d.log.Error("o WhatsApp recusou esta versão")
		d.disableAutoReconnect()
		d.setNote(outdatedNote)
	case *events.Picture:
		d.onPicture(ctx, e)
		d.groupPhotoLine(ctx, e)
	case *events.Archive:
		// O whatsmeow já gravou no ChatSettings; só avisa as TUIs.
		d.pushChat(d.normalize(ctx, e.JID).String())
	case *events.Mute:
		d.pushChat(d.normalize(ctx, e.JID).String())
	case *events.Pin:
		d.pushChat(d.normalize(ctx, e.JID).String())
	case *events.AppStateSyncError:
		d.onAppStateSyncError(e)
	case *events.AppStateSyncComplete:
		d.onAppStateSyncComplete(e)
	case *events.AppState:
		if !d.onLockChat(e) {
			d.onAppState(e)
		}
	case *events.CallOffer:
		d.onCallOffer(e)
	case *events.CallAccept:
		d.onCallAccept(e)
	case *events.CallReject:
		d.onCallReject(e)
	case *events.CallTerminate:
		d.onCallTerminate(e)
	case *events.LabelEdit:
		d.onLabelEdit(e)
	case *events.LabelAssociationChat:
		d.onLabelChat(ctx, e)
	case *events.Blocklist:
		d.onBlocklist(ctx, e)
	case *events.DeleteChat:
		// Conversa apagada no celular: some daqui também.
		if !e.FromFullSync {
			if err := d.st.DeleteChat(d.normalize(ctx, e.JID).String()); err == nil {
				d.srv.Broadcast(ipc.EvReload, nil)
				d.scheduleUnreadPush()
			}
		}
	case *events.ClearChat:
		d.onClearChat(ctx, e)
	case *events.UserStatusMute:
		d.onStatusMute(ctx, e)
	case *events.Star:
		d.onStar(ctx, e)
	case *events.DeleteForMe:
		d.onDeleteForMe(ctx, e)
	case *events.Receipt:
		d.onReceipt(ctx, e)
	case *events.MarkChatAsRead:
		d.onMarkChatAsRead(ctx, e)
	case *events.ChatPresence:
		d.onChatPresence(ctx, e)
	case *events.Presence:
		d.onPresence(ctx, e)
	case *events.OfflineSyncPreview:
		if e.Total > 0 {
			d.startOfflineSync(e.Total)
		}
	case *events.OfflineSyncCompleted:
		d.finishOfflineSync(e.Count, false)
	}
}

// onMessage devolve false quando a mensagem devia ser gravada e o banco falhou:
// quem recebe do WhatsApp então não confirma, para ela chegar de novo.
func (d *Daemon) onMessage(ctx context.Context, e *events.Message, live bool) (saved bool) {
	return d.onMessageIn(ctx, d.st, e, live, nil)
}

func (d *Daemon) onMessageIn(ctx context.Context, st *store.Store, e *events.Message, live bool, cache *historyCache) (saved bool) {
	if live {
		d.noteOfflineItem()
	}
	isStatus := isStatusJID(e.Info.Chat)
	unwrapEvent(e)
	chat := d.normCached(ctx, cache, e.Info.Chat)
	if cache != nil && isHistoryProtocolMsg(e.Message) {
		cache.postOps = append(cache.postOps, pendingHistoryOp{protoEvt: e})
		return true
	}
	if d.onEphemeralSetting(ctx, e) || d.onPollVote(ctx, e) || d.onEventResponse(ctx, e) || d.onPinMessage(ctx, e) ||
		d.onKeepInChat(ctx, e) || d.onChange(ctx, e, live) { // edição, remoção ou reação: muda outra mensagem
		d.dropPendingIn(st, chat.String(), e.Info.ID, cache == nil)
		return true
	}
	kind, text := describe(e.Message)
	if e.Message.GetCallLogMesssage() != nil && chat.Server != types.GroupServer {
		kind = "" // conversa individual: a linha sai dos eventos da chamada
	}
	if kind == "" {
		d.dropPendingIn(st, chat.String(), e.Info.ID, cache == nil)
		return true
	}
	sender := d.normCached(ctx, cache, e.Info.Sender)
	m := ipc.Message{
		ID:         e.Info.ID,
		Chat:       chat.String(),
		Sender:     sender.String(),
		SenderName: d.contactNameCached(ctx, cache, sender, e.Info.PushName),
		FromMe:     e.Info.IsFromMe,
		TS:         e.Info.Timestamp.UnixMilli(),
		Kind:       kind,
		Text:       text,
		Quote:      quoteOf(e.Message),
		Expires:    expiresAt(e.Message, e.Info.Timestamp),
	}
	if isStatus {
		m.Expires = e.Info.Timestamp.Add(statusTTL).UnixMilli() // status some em 24 h
	}
	if m.Expires > 0 && m.Expires <= time.Now().UnixMilli() {
		return true // temporária que já venceu (histórico antigo)
	}
	if m.Quote != nil && m.Quote.Sender != "" {
		if q, err := types.ParseJID(m.Quote.Sender); err == nil {
			m.Quote.Sender = d.normCached(ctx, cache, q).String()
		}
	}
	raw, err := proto.Marshal(e.Message)
	if err != nil {
		raw = nil
	}
	if m.FromMe {
		// Enviada por você em outro aparelho: o contato "você" na agenda tem
		// o próprio número como nome.
		m.SenderName = "você"
	}
	isGroup := chat.Server == types.GroupServer
	if from := e.Info.Chat.ToNonAD(); from != chat {
		d.dropPendingIn(st, from.String(), m.ID, cache == nil) // a linha ficou pelo LID, antes de o número ser conhecido
	}
	if !isStatus && d.fillPendingIn(ctx, st, m, raw, cache == nil) {
		if cache != nil {
			cache.postOps = append(cache.postOps, pendingHistoryOp{chat: m.Chat, id: m.ID})
		}
		return true // era esperada: já contou e notificou
	}
	isNew, err := st.SaveMessage(m, raw, isGroup, live && !m.FromMe)
	if err != nil {
		d.log.Error("gravando mensagem", "err", err)
		return false
	}
	if !isNew && historyEdit(e) {
		if cache != nil {
			cache.postOps = append(cache.postOps, pendingHistoryOp{chat: m.Chat, id: m.ID, editEvt: e})
		} else {
			// Edição vinda do histórico (do seu celular): o whatsmeow a entrega
			// como mensagem com o ID do alvo.
			d.changeMu.Lock()
			if now, oldRaw, err := st.Message(m.Chat, m.ID); err == nil && !ownLine(now) {
				d.applyEdit(now, oldRaw, e.Message, e.Info.Timestamp, live)
			}
			d.changeMu.Unlock()
		}
	}
	if isNew {
		if cache != nil {
			cache.postOps = append(cache.postOps, pendingHistoryOp{chat: m.Chat, id: m.ID})
		} else if d.applyPending(ctx, m.Chat, m.ID) {
			// Já tinha sido editada ou apagada antes de chegar.
			if now, nowRaw, err := st.Message(m.Chat, m.ID); err == nil {
				now.SenderName, m, raw = m.SenderName, now, nowRaw
			}
		}
	}
	if e.Info.ServerID != 0 {
		_ = st.SetServerID(m.Chat, m.ID, int(e.Info.ServerID)) // canal: reagir e marcar visto
	}
	if isStatus {
		if live && isNew && !d.inOfflineBulk() {
			d.pushStatuses()
		}
		return true // status: sem notificação nem lista; a tela de status lê do banco
	}
	if !live || !isNew {
		return true
	}
	if d.inOfflineBulk() {
		if secs := int(contextInfo(e.Message).GetExpiration()); secs > 0 && !m.FromMe {
			d.setChatEphemeral(m.Chat, secs)
		}
		return true
	}
	// Quem manda numa conversa temporária manda com o prazo dela: serve para
	// aprender o prazo se o aviso de mudança se perdeu.
	if secs := int(contextInfo(e.Message).GetExpiration()); secs > 0 && !m.FromMe {
		d.setChatEphemeral(m.Chat, secs)
	}
	m.HasRaw = len(raw) > 0
	if m.Kind != "revoked" {
		m.MentionsMe = d.mentionsMe(e.Message)
	}
	one := []ipc.Message{m}
	d.fillSenders(ctx, one)
	d.fillMentions(ctx, one)
	d.fillThumbs(one)
	d.fillCards(one)
	d.fillReactions(one)
	m = one[0]
	d.srv.Broadcast(ipc.EvMessage, m)
	d.ensureName(chat)
	c := d.pushChat(m.Chat)
	if !m.FromMe && m.Kind != "revoked" {
		d.goSafe("notificação", func() { d.notify(m, chat, c.Name) })
	}
	return true
}

// historyEdit: a mensagem do histórico é uma edição (ParseWebMessage troca o
// ID pelo do alvo e deixa só o conteúdo).
func historyEdit(e *events.Message) bool {
	return e.SourceWebMsg != nil &&
		unwrapContent(e.SourceWebMsg.GetMessage()).GetProtocolMessage().GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT
}

func isHistoryProtocolMsg(msg *waE2E.Message) bool {
	return msg.GetProtocolMessage() != nil ||
		msg.GetReactionMessage() != nil ||
		msg.GetEncReactionMessage() != nil ||
		msg.GetPollUpdateMessage() != nil ||
		msg.GetEncEventResponseMessage() != nil ||
		msg.GetPinInChatMessage() != nil ||
		msg.GetKeepInChatMessage() != nil
}

func (d *Daemon) onHistory(ctx context.Context, e *events.HistorySync) {
	convs := e.Data.GetConversations()
	n := 0
	onDemand := e.Data.GetSyncType() == waHistorySync.HistorySync_ON_DEMAND
	cache := newHistoryCache()
	d.updateHistorySync(int(e.Data.GetProgress()))

	for _, c := range convs {
		jid, err := types.ParseJID(c.GetID())
		if err != nil {
			continue
		}
		jid = d.normCached(ctx, cache, jid)
		isGroup := jid.Server == types.GroupServer
		ts := int64(c.GetConversationTimestamp()) * 1000
		msgs := c.GetMessages()
		batchSize := max(1, historyBatchSize)
		for i := 0; i < len(msgs) || (i == 0 && !onDemand); i += batchSize {
			end := min(len(msgs), i+batchSize)
			chunk := msgs[i:end]
			first := i == 0
			err := d.st.WithTx(func(tx *store.Store) error {
				if !onDemand && first {
					if err := tx.UpsertChat(jid.String(), c.GetName(), isGroup, ts, int(c.GetUnreadCount())); err != nil {
						d.log.Error("history: chat", "err", err)
						return err
					}
					if c.LimitSharing != nil {
						_, _ = tx.SetRestricted(jid.String(), c.GetLimitSharing())
					}
					// Só com o campo presente: pedaços parciais do histórico vêm sem ele
					// e não podem zerar um prazo conhecido.
					if c.GetEphemeralExpiration() > 0 || c.GetEphemeralSettingTimestamp() > 0 {
						if _, err := tx.SetEphemeral(jid.String(), int(c.GetEphemeralExpiration())); err != nil {
							d.log.Warn("history: prazo de temporárias", "err", err)
						}
					}
				}
				for _, hm := range chunk {
					evt, err := d.cli.ParseWebMessage(jid, hm.GetMessage())
					if err != nil {
						continue
					}
					d.onMessageIn(ctx, tx, evt, false, cache)
					if !onDemand {
						d.historyReactions(ctx, tx, cache, jid, hm.GetMessage())
					}
					d.historyPolls(ctx, tx, cache, jid, hm.GetMessage())
					d.historyRSVPs(ctx, tx, cache, jid, hm.GetMessage())
					if !onDemand {
						if hm.GetMessage().GetStarred() {
							_, _ = tx.SetStarred(jid.String(), evt.Info.ID, true)
						}
						if evt.Info.IsFromMe {
							d.historyReceipts(ctx, tx, cache, jid.String(), evt.Info.ID, hm.GetMessage().GetUserReceipt())
							if st := historyStatus(hm.GetMessage().GetStatus()); st > 0 {
								_ = tx.SetStatus(jid.String(), []string{evt.Info.ID}, st)
							}
						}
					}
					n++
				}
				return nil
			})
			if err != nil {
				break
			}
			if len(msgs) == 0 {
				break
			}
		}
	}
	for _, op := range cache.postOps {
		if op.protoEvt != nil {
			d.onMessage(ctx, op.protoEvt, false)
			continue
		}
		if op.editEvt != nil {
			d.changeMu.Lock()
			if now, oldRaw, err := d.st.Message(op.chat, op.id); err == nil && !ownLine(now) {
				d.applyEdit(now, oldRaw, op.editEvt.Message, op.editEvt.Info.Timestamp, false)
			}
			d.changeMu.Unlock()
			continue
		}
		d.applyPending(ctx, op.chat, op.id)
	}
	d.log.Info("history sync", "tipo", e.Data.GetSyncType().String(),
		"progresso", e.Data.GetProgress(), "chats", len(convs), "mensagens", n)
	// A TUI recarrega a lista inteira em vez de receber milhares de eventos.
	d.srv.Broadcast(ipc.EvReload, nil)
	d.scheduleUnreadPush()
}

// pushChat avisa as TUIs de que um chat mudou, se ele aparece na lista (o
// trancado, o vazio e os status não), e o devolve a quem chamou.
func (d *Daemon) pushChat(jid string) ipc.Chat {
	c, err := d.st.Chat(jid)
	if err != nil {
		return ipc.Chat{JID: jid, Name: jid}
	}
	d.decorate(context.Background(), &c)
	if d.st.Listable(jid) {
		d.srv.Broadcast(ipc.EvChat, c)
	}
	d.scheduleUnreadPush()
	return c
}

// ---------- nomes e JIDs ----------

// normalize troca o JID de LID (identificador oculto que o WhatsApp vem
// adotando) pelo número de telefone quando o mapeamento é conhecido, para a
// mesma conversa não aparecer duas vezes na lista.
func (d *Daemon) normalize(ctx context.Context, jid types.JID) types.JID {
	jid = jid.ToNonAD()
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	if id := d.cli.Store.ID; id != nil && d.cli.Store.LID.User != "" && jid.User == d.cli.Store.LID.User {
		return id.ToNonAD() // o seu próprio LID nem sempre está no mapa
	}
	if pn, err := d.cli.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
		return pn.ToNonAD()
	}
	return jid
}

func (d *Daemon) contactName(ctx context.Context, jid types.JID, pushName string) string {
	if n := d.knownName(ctx, jid); n != "" {
		return n
	}
	if pushName != "" {
		return pushName
	}
	if jid.Server == types.DefaultUserServer {
		return "+" + jid.User
	}
	return jid.User
}

// knownName devolve o nome que o whatsmeow conhece (agenda, perfil
// comercial ou nome de perfil), ou "" se não houver nenhum.
func (d *Daemon) knownName(ctx context.Context, jid types.JID) string {
	c, err := d.cli.Store.Contacts.GetContact(ctx, jid)
	if err != nil || !c.Found {
		return ""
	}
	for _, n := range []string{c.FullName, c.FirstName, c.BusinessName} {
		if n != "" {
			return n
		}
	}
	if c.PushName != "" {
		return "~" + c.PushName // como o WhatsApp mostra quem não está na agenda
	}
	return ""
}

// fillSenders resolve o nome do remetente na hora da leitura. Gravar só o
// nome visto na chegada congelaria "+5584…": no history sync os nomes de
// perfil chegam depois das mensagens.
func (d *Daemon) fillSenders(ctx context.Context, msgs []ipc.Message) {
	cache := map[string]string{}
	for i := range msgs {
		m := &msgs[i]
		if m.FromMe {
			m.SenderName = "você"
		} else {
			name, ok := cache[m.Sender]
			if !ok {
				if jid, err := types.ParseJID(m.Sender); err == nil {
					name = d.knownName(ctx, jid)
				}
				cache[m.Sender] = name
			}
			if name != "" {
				m.SenderName = name
			}
		}
		if q := m.Quote; q != nil {
			q.SenderName = d.senderLabel(ctx, q.Sender, cache)
		}
		if m.Kind != "text" && m.Kind != "other" && m.Kind != "revoked" {
			m.Media = cachedMedia(m.ID)
		}
	}
}

// senderLabel dá nome a um JID citado: "você", contato, ou o número.
func (d *Daemon) senderLabel(ctx context.Context, sender string, cache map[string]string) string {
	jid, err := types.ParseJID(sender)
	if err != nil || sender == "" {
		return ""
	}
	if id := d.cli.Store.ID; id != nil && jid.User == id.User {
		return "você"
	}
	if n, ok := cache[sender]; ok && n != "" {
		return n
	}
	return d.contactName(ctx, jid, "")
}

// decorate completa um chat do banco com o que vem do whatsmeow: nome,
// tipo e as configurações sincronizadas do celular (arquivado, mudo, fixado).
func (d *Daemon) decorate(ctx context.Context, c *ipc.Chat) {
	d.fillName(ctx, c)
	c.Lists = d.st.ChatLabels(c.JID)
	defer d.fillCommunity(c) // depois do Kind, que sai do JID logo abaixo
	jid, err := types.ParseJID(c.JID)
	if err != nil {
		return
	}
	switch jid.Server {
	case types.GroupServer:
		c.Kind = "group"
	case types.NewsletterServer:
		c.Kind = "channel"
	default:
		c.Kind = "dm"
	}
	s := d.chatSettings(ctx, jid)
	c.Archived = s.Archived
	c.Pinned = s.Pinned
	c.Muted = s.MutedUntil.After(time.Now())
	c.Blocked = d.isBlocked(c.JID)
	if muted, ok := channelMuted(c.JID); ok {
		c.Muted = muted
	}
}

// chatSettings junta as configurações do celular gravadas pelo número e
// pelo LID: o WhatsApp grava a maioria pelo LID (314 de 435 na conta dele),
// e o zapterm guarda os chats pelo número. Procurar só pelo número perdia
// fixados, arquivados e silenciados.
func (d *Daemon) chatSettings(ctx context.Context, jid types.JID) types.LocalChatSettings {
	var out types.LocalChatSettings
	merge := func(j types.JID) {
		s, err := d.cli.Store.ChatSettings.GetChatSettings(ctx, j)
		if err != nil || !s.Found {
			return
		}
		out.Found = true
		out.Archived = out.Archived || s.Archived
		out.Pinned = out.Pinned || s.Pinned
		if s.MutedUntil.After(out.MutedUntil) {
			out.MutedUntil = s.MutedUntil
		}
	}
	merge(jid)
	switch jid.Server {
	case types.DefaultUserServer:
		if lid, err := d.cli.Store.LIDs.GetLIDForPN(ctx, jid); err == nil && !lid.IsEmpty() {
			merge(lid)
		}
	case types.HiddenUserServer:
		if pn, err := d.cli.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
			merge(pn)
		}
	}
	return out
}

func (d *Daemon) fillName(ctx context.Context, c *ipc.Chat) {
	jid, err := types.ParseJID(c.JID)
	if err == nil && (jid.Server == types.DefaultUserServer || jid.Server == types.HiddenUserServer) {
		// Pessoa: o nome da agenda vale mais que o gravado no pareamento, que
		// não acompanha quando você renomeia o contato.
		if n := d.knownName(ctx, jid); n != "" && (c.Name == "" || !strings.HasPrefix(n, "~")) {
			c.Name = n
		}
	}
	if c.Name != "" {
		return
	}
	if err != nil {
		c.Name = c.JID
		return
	}
	switch jid.Server {
	case types.GroupServer:
		c.Name = "(grupo)"
		d.ensureName(jid)
		return
	case types.NewsletterServer:
		c.Name = "(canal)"
		d.ensureName(jid)
		return
	}
	c.Name = d.contactName(ctx, jid, "")
}

// ensureName busca no servidor o nome de um grupo ou canal que chegou sem
// nome (mensagem ao vivo, ou history sync incompleto), uma vez por execução.
func (d *Daemon) ensureName(jid types.JID) {
	if jid.Server != types.GroupServer && jid.Server != types.NewsletterServer {
		return
	}
	if _, loaded := d.groupNameFetch.LoadOrStore(jid.String(), struct{}{}); loaded {
		return
	}
	d.goSafe("nome do grupo", func() {
		if c, err := d.st.Chat(jid.String()); err == nil && c.Name != "" {
			return
		}
		// Sem o nome no fim (falha de rede, nome vazio), a próxima mensagem
		// do chat tenta de novo: só a busca que deu certo fica marcada.
		done := false
		defer func() {
			if !done {
				d.groupNameFetch.Delete(jid.String())
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var name string
		if jid.Server == types.GroupServer {
			get := d.groupInfoFn
			if get == nil {
				get = d.cli.GetGroupInfo
			}
			info, err := get(ctx, jid)
			if err != nil {
				d.log.Warn("nome do grupo", "jid", jid, "err", err)
				return
			}
			name = info.Name
		} else {
			info, err := d.cli.GetNewsletterInfo(ctx, jid)
			if err != nil {
				d.log.Warn("nome do canal", "jid", jid, "err", err)
				return
			}
			name = info.ThreadMeta.Name.Text
		}
		if name == "" {
			return
		}
		if err := d.st.SetChatName(jid.String(), name); err == nil {
			done = true
			d.pushChat(jid.String())
		}
	})
}

// ---------- pedidos da TUI ----------

func (d *Daemon) handle(conn uint64, req ipc.Request) (res any, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	defer func() {
		// Um pedido não derruba o daemon (ex.: a sessão saiu no meio dele).
		if r := recover(); r != nil {
			d.log.Error("pedido falhou", "op", req.Op, "panic", r)
			res, err = nil, fmt.Errorf("erro interno em %s", req.Op)
		}
	}()
	// Valem também sem sessão (pareamento): a TUI confere a versão e pode
	// pedir que o daemon velho saia antes de qualquer outra coisa.
	switch req.Op {
	case ipc.OpHello:
		return ipc.Hello{Version: buildinfo.V(), Proto: ipc.ProtoVersion, PID: os.Getpid()}, nil
	case ipc.OpShutdown:
		d.log.Info("encerrando a pedido (shutdown)")
		d.exitSoon()
		return nil, nil
	}
	if !d.paired() {
		data, _, err := d.handleUnpaired(ctx, req)
		return data, err
	}
	if !statusOpAllowed(req) {
		return nil, errStatusSend
	}
	if err := d.lineOpAllowed(req); err != nil {
		return nil, err
	}
	switch req.Op {
	case ipc.OpPairPhone:
		return nil, errors.New("este computador já está conectado")
	case ipc.OpStatus:
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.status, nil
	case ipc.OpChats:
		chats, err := d.st.Chats()
		if err != nil {
			return nil, err
		}
		for i := range chats {
			d.decorate(ctx, &chats[i])
		}
		return chats, nil
	case ipc.OpUnread:
		return d.unreadSummary(ctx), nil
	case ipc.OpShowUI:
		return nil, d.showUI()
	case ipc.OpProfile:
		pctx, pcancel := context.WithTimeout(context.Background(), time.Minute)
		defer pcancel()
		return d.profile(pctx, req.Chat)
	case ipc.OpPollVote:
		return nil, d.pollVote(ctx, req.Chat, req.Msg, req.Options)
	case ipc.OpSentCheck:
		return d.sentCheck(req.Chat, req.Options)
	case ipc.OpMsgInfo:
		return d.msgInfo(ctx, req.Chat, req.Msg)
	case ipc.OpSendAlbum:
		actx, acancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer acancel()
		return d.once(actx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendAlbum(ctx, req.Chat, req.Paths, req.MsgIDs, req.Text, req.ReplyTo, parseSendOpts(req.Options))
		})
	case ipc.OpSendPoll:
		return d.once(ctx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendPoll(ctx, req.Chat, req.Text, req.Options, req.Seconds == 1)
		})
	case ipc.OpSendEvent:
		desc, place := "", ""
		if len(req.Options) > 0 {
			desc = req.Options[0]
		}
		if len(req.Options) > 1 {
			place = req.Options[1]
		}
		return d.once(ctx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendEvent(ctx, req.Chat, req.Text, req.Before, desc, place)
		})
	case ipc.OpSendContact:
		return d.once(ctx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendContact(ctx, req.Chat, req.Msg, req.Text)
		})
	case ipc.OpAmAdmin:
		return d.amAdmin(ctx, req.Chat)
	case ipc.OpGroupState:
		return d.groupState(ctx, req.Chat)
	case ipc.OpContacts:
		return d.contacts(ctx)
	case ipc.OpGroupByLink:
		return d.groupByLink(ctx, req.Text)
	case ipc.OpJoinLink:
		return d.joinLink(ctx, req.Text)
	case ipc.OpRejectCall:
		return nil, d.rejectCall(ctx, req.Chat, req.Msg)
	case ipc.OpCalls:
		return d.ongoingCalls(), nil
	case ipc.OpAnswerCall:
		return nil, d.answerCall(conn, req.Chat, req.Msg)
	case ipc.OpStartCall:
		return nil, d.startCall(conn, req.Chat, req.Text == "video")
	case ipc.OpHangupCall:
		return nil, d.hangupCall()
	case ipc.OpMuteCall:
		return nil, d.muteCall(req.Text == "1")
	case ipc.OpCallVideo:
		return nil, d.toggleCallVideo(req.Text == "1")
	case ipc.OpCallAddParticipant:
		return nil, d.addCallParticipant(ctx, req.Chat)
	case ipc.OpGroupMember:
		return nil, d.groupMember(ctx, req.Chat, req.Msg, req.Text)
	case ipc.OpInviteLink:
		return d.inviteLink(ctx, req.Chat, req.Text == "reset")
	case ipc.OpPin:
		return nil, d.pin(ctx, req.Chat, req.Msg, req.Seconds)
	case ipc.OpPins:
		return d.pins(ctx, req.Chat)
	case ipc.OpKeep:
		return nil, d.keepInChat(ctx, req.Chat, req.Msg, req.Text == "1")
	case ipc.OpStar:
		return nil, d.star(ctx, req.Chat, req.Msg, req.Text == "1")
	case ipc.OpStarred:
		return d.starred(ctx)
	case ipc.OpDeleteMe:
		return nil, d.deleteForMe(ctx, req.Chat, req.Msg)
	case ipc.OpRefetch:
		return nil, d.refetch(ctx, req.Chat, req.Before)
	case ipc.OpGallery:
		return d.gallery(context.Background(), req)
	case ipc.OpNewGroup:
		return d.createGroup(ctx, req.Text, req.Options)
	case ipc.OpGroupSet:
		if len(req.Options) != 1 {
			return nil, errors.New("falta o valor")
		}
		return nil, d.groupSetting(ctx, req.Chat, req.Text, req.Options[0])
	case ipc.OpGroupReqs:
		return d.groupRequests(ctx, req.Chat)
	case ipc.OpChannelDir:
		return d.channelDirectory(ctx, req.Text)
	case ipc.OpFollow:
		return nil, d.followChannel(ctx, req.Chat, req.Text)
	case ipc.OpNewChannel:
		desc := ""
		if len(req.Options) > 0 {
			desc = req.Options[0]
		}
		return d.createChannel(ctx, req.Text, desc)
	case ipc.OpStatuses:
		return d.statuses(ctx)
	case ipc.OpViewStatus:
		return nil, d.viewStatus(ctx, req.Chat, req.Options)
	case ipc.OpPostStatus:
		pctx, pcancel := context.WithTimeout(context.Background(), 10*time.Minute) // vídeo grande demora a subir
		defer pcancel()
		return nil, d.postStatus(pctx, req.Text, req.Path)
	case ipc.OpAudience:
		return d.audience(ctx)
	case ipc.OpDelStatus:
		return nil, d.deleteStatus(ctx, req.Msg)
	case ipc.OpEventRSVP:
		return nil, d.eventRSVP(ctx, req.Chat, req.Msg, req.Text)
	case ipc.OpSubGroups:
		return d.subGroups(ctx, req.Chat)
	case ipc.OpLists:
		return d.lists()
	case ipc.OpLogout:
		return nil, d.logout(ctx)
	case ipc.OpMe:
		return d.meScreen(ctx)
	case ipc.OpSetMe:
		if len(req.Options) != 1 {
			return nil, errors.New("falta o valor")
		}
		return nil, d.setMe(ctx, req.Text, req.Options[0])
	case ipc.OpSearch:
		return d.search(ctx, req.Chat, req.Text, req.Limit)
	case ipc.OpMessages:
		var msgs []ipc.Message
		var err error
		if req.After > 0 {
			msgs, err = d.st.MessagesAfter(req.Chat, req.Limit, req.After)
		} else {
			msgs, err = d.st.Messages(req.Chat, req.Limit, req.Before)
		}
		if err != nil {
			return nil, err
		}
		d.fillSenders(ctx, msgs)
		d.fillMentions(ctx, msgs)
		d.fillThumbs(msgs)
		d.fillCards(msgs)
		d.fillReactions(msgs)
		d.fillTranscripts(msgs)
		return msgs, nil
	case ipc.OpSend:
		return d.once(ctx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.send(ctx, req.Chat, req.Text, req.ReplyTo, req.Mentions)
		})
	case ipc.OpCheckNumber:
		return d.checkNumber(ctx, req.Text)
	case ipc.OpChatAction:
		return nil, d.chatAction(ctx, req.Chat, req.Text)
	case ipc.OpMembers:
		return d.groupMembers(ctx, req.Chat)
	case ipc.OpRead:
		return nil, d.markRead(ctx, req.Chat)
	case ipc.OpViewing:
		d.notif.setViewing(conn, req.Chat)
		d.syncAvailability()
		d.subscribePresence(req.Chat)
		return nil, nil
	case ipc.OpTyping:
		return nil, d.sendTyping(ctx, req.Chat, req.Text)
	case ipc.OpAvatar:
		// Prazo próprio: a fila espaça os pedidos ao servidor.
		actx, acancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer acancel()
		return d.avatar(actx, req.Chat)
	case ipc.OpStickers:
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer scancel()
		if req.Text == "recent" {
			list, err := d.recentStickers(sctx)
			return ipc.StickerPage{Stickers: list, Next: -1}, err
		}
		return d.favoriteStickers(sctx, int(req.Before), req.Limit)
	case ipc.OpSendSticker:
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer scancel()
		return d.once(sctx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendSticker(ctx, req.Chat, req.SrcChat, req.Msg, req.ReplyTo)
		})
	case ipc.OpRevoke:
		return nil, d.revoke(ctx, req.Chat, req.Msg)
	case ipc.OpEdit:
		return nil, d.edit(ctx, req.Chat, req.Msg, req.Text)
	case ipc.OpForward:
		fctx, fcancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer fcancel()
		return d.forward(fctx, req.Chat, req.SrcChat, req.Msg)
	case ipc.OpReact:
		return nil, d.react(ctx, req.Chat, req.Msg, req.Text)
	case ipc.OpSendFile:
		fctx, fcancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer fcancel()
		return d.once(fctx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendFile(ctx, req.Chat, req.Path, req.Text, req.ReplyTo, parseSendOpts(req.Options))
		})
	case ipc.OpSendAudio:
		actx, acancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer acancel()
		return d.once(actx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendAudio(ctx, req.Chat, req.Path, req.Seconds, req.ReplyTo)
		})
	case ipc.OpSendImage:
		ictx, icancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer icancel()
		return d.once(ictx, req.Chat, req.MsgID, func(ctx context.Context) (any, error) {
			return d.sendImage(ctx, req.Chat, req.Path, req.Text, req.ReplyTo, parseSendOpts(req.Options))
		})
	case ipc.OpTranscribe:
		// Do contexto do Run: ao encerrar o daemon, o whisper para junto.
		tctx, tcancel := context.WithTimeout(d.baseCtx(), 10*time.Minute)
		defer tcancel()
		return d.transcribe(tctx, req.Chat, req.Msg)
	case ipc.OpMedia:
		// Vídeo grande demora; o prazo de 25s dos outros pedidos é curto.
		mctx, mcancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer mcancel()
		return d.downloadMedia(mctx, req.Chat, req.Msg)
	}
	return nil, fmt.Errorf("operação desconhecida: %q", req.Op)
}

func (d *Daemon) send(ctx context.Context, chat, text, replyTo string, mentions []string) (any, error) {
	text = strings.TrimRight(text, " \n")
	if text == "" {
		return nil, errors.New("mensagem vazia")
	}
	jid, err := types.ParseJID(chat)
	if err != nil {
		return nil, fmt.Errorf("chat inválido: %w", err)
	}
	ci, quote, err := d.replyContext(chat, replyTo)
	if err != nil {
		return nil, err
	}
	if len(mentions) > 0 {
		if ci == nil {
			ci = &waE2E.ContextInfo{}
		}
		ci.MentionedJID = mentions
	}
	msg := &waE2E.Message{Conversation: proto.String(text)}
	if ci != nil {
		msg = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(text), ContextInfo: ci,
		}}
	}
	d.withLinkPreview(ctx, msg, text)
	return d.sendAndStore(ctx, jid, msg, ipc.Message{Kind: "text", Text: text, Quote: quote}, nil)
}

// replyContext monta a citação de uma resposta (nil, nil se replyTo for "").
func (d *Daemon) replyContext(chat, replyTo string) (*waE2E.ContextInfo, *ipc.Quote, error) {
	if replyTo == "" {
		return nil, nil, nil
	}
	// "grupo|id": responder em privado cita a mensagem do grupo.
	src := chat
	if c, id, ok := strings.Cut(replyTo, "|"); ok {
		src, replyTo = c, id
	}
	orig, origRaw, err := d.st.Message(src, replyTo)
	if err != nil {
		return nil, nil, fmt.Errorf("mensagem respondida não encontrada: %w", err)
	}
	if orig.Kind == ipc.KindSystem || orig.Kind == ipc.KindWaiting {
		return nil, nil, errOwnLine
	}
	if orig.Kind == "revoked" {
		return nil, nil, errRevoked
	}
	// O celular mostra a citação a partir de QuotedMessage. Com o
	// protobuf original vai a mensagem exata (com miniatura, se for foto);
	// sem ele (history sync antigo), vai só o texto.
	quoted := &waE2E.Message{Conversation: proto.String(orig.Text)}
	if len(origRaw) > 0 {
		var q waE2E.Message
		if proto.Unmarshal(origRaw, &q) == nil {
			quoted = &q
		}
	}
	participant := orig.Sender
	if orig.FromMe {
		participant = d.cli.Store.ID.ToNonAD().String()
	}
	ci := &waE2E.ContextInfo{
		StanzaID:      proto.String(orig.ID),
		Participant:   proto.String(participant),
		QuotedMessage: quoted,
	}
	if src != chat {
		ci.RemoteJID = proto.String(src) // a citação vem de outra conversa
	}
	return ci, &ipc.Quote{ID: orig.ID, Sender: participant, Text: orig.Text}, nil
}

// sendAndStore envia, grava no banco e avisa as TUIs. m traz só Kind, Text,
// Quote e Media; o resto vem da resposta do servidor. afterSend roda com o ID
// definitivo antes do broadcast (a imagem usa para entrar no cache).
func (d *Daemon) sendAndStore(ctx context.Context, jid types.JID, msg *waE2E.Message, m ipc.Message, afterSend func(id string) *ipc.Media) (any, error) {
	if isStatusJID(jid) {
		return nil, errStatusSend // nem chega a montar: sendMessage também recusa
	}
	// Conversa temporária: a mensagem leva o prazo, senão não some.
	secs := d.st.Ephemeral(jid.String())
	withExpiration(msg, uint32(secs))
	resp, err := d.sendMessage(ctx, jid, msg)
	if err != nil {
		return nil, err
	}
	me := d.cli.Store.ID.ToNonAD()
	m.ID, m.Chat, m.Sender, m.SenderName = resp.ID, jid.String(), me.String(), "você"
	m.FromMe, m.TS = true, resp.Timestamp.UnixMilli()
	if secs > 0 {
		m.Expires = resp.Timestamp.Add(time.Duration(secs) * time.Second).UnixMilli()
	}
	raw, _ := proto.Marshal(msg)
	m.Status = 1 // o servidor aceitou: um tracinho
	if _, err := d.st.SaveMessage(m, raw, jid.Server == types.GroupServer, false); err != nil {
		d.log.Error("gravando enviada", "err", err)
	}
	_ = d.st.SetStatus(m.Chat, []string{m.ID}, 1)
	if d.applyPending(ctx, m.Chat, m.ID) {
		defer d.pushChanged(m.Chat, m.ID) // mudou em outro aparelho antes de a resposta chegar
	}
	one := []ipc.Message{m}
	d.fillSenders(ctx, one)
	d.fillMentions(ctx, one)
	d.fillThumbs(one)
	d.fillCards(one)
	d.fillReactions(one)
	m = one[0]
	if afterSend != nil {
		m.Media = afterSend(m.ID)
	}
	m.HasRaw = true
	d.srv.Broadcast(ipc.EvMessage, m)
	d.pushChat(m.Chat)
	return m, nil
}

// markRead manda o recibo de leitura (os tracinhos azuis) das mensagens não
// lidas e zera o contador.
func (d *Daemon) markRead(ctx context.Context, chat string) error {
	c, err := d.st.Chat(chat)
	if err != nil {
		return err
	}
	if c.Unread == 0 {
		return nil
	}
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	msgs, err := d.st.Messages(chat, c.Unread+20, 0)
	if err != nil {
		return err
	}
	if jid.Server == types.NewsletterServer {
		// Canal: "visto" conta as visualizações das atualizações.
		var ids []string
		for _, m := range msgs {
			ids = append(ids, m.ID)
		}
		sids, _ := d.st.ServerIDs(chat, ids)
		var list []types.MessageServerID
		for _, sid := range sids {
			list = append(list, types.MessageServerID(sid))
		}
		if len(list) > 0 && d.cfg.Privacy.ReadReceipts {
			if err := d.cli.NewsletterMarkViewed(ctx, jid, list); err != nil {
				d.log.Warn("canal: marcar visto", "err", err)
			}
		}
		if err := d.st.MarkRead(chat); err != nil {
			return err
		}
		d.pushChat(chat)
		return nil
	}
	bySender := map[string][]types.MessageID{}
	for _, m := range msgs {
		if !m.FromMe && !ownLine(m) {
			bySender[m.Sender] = append(bySender[m.Sender], m.ID)
		}
	}
	for s, ids := range bySender {
		sender, _ := types.ParseJID(s)
		if jid.Server != types.GroupServer {
			sender = types.EmptyJID
		}
		if !d.cfg.Privacy.ReadReceipts {
			continue // [privacy] read_receipts = false: lê sem avisar
		}
		if err := d.cli.MarkRead(ctx, ids, time.Now(), jid, sender); err != nil {
			d.log.Warn("recibo de leitura", "err", err)
		}
	}
	if err := d.st.MarkRead(chat); err != nil {
		return err
	}
	d.pushChat(chat)
	return nil
}
