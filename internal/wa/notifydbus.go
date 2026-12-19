package wa

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"

	"github.com/arthurhmarinho/zapterm/internal/paths"
	"github.com/arthurhmarinho/zapterm/packaging"
)

// desktop fala com o servidor de notificações (Noctalia, no Sway dele)
// direto pelo D-Bus, em vez do notify-send, para receber o clique e a
// resposta digitada na própria notificação:
//   - ação "default" (clicar na notificação) → abrir o chat;
//   - "inline-reply" (extensão que o Noctalia e o Plasma anunciam) → o
//     texto chega no sinal NotificationReplied e vira mensagem.
//
// https://specifications.freedesktop.org/notification-spec/latest/
type desktop struct {
	conn    *dbus.Conn
	obj     dbus.BusObject
	reply   bool // servidor aceita resposta embutida
	appIcon string
	badge   bool // o servidor não mostra o ícone do app junto da foto
	mu      sync.Mutex
	chatOf  map[uint32]string // id da notificação → chat
	onOpen  func(chat string)
	onReply func(chat, text string)
	// onAction recebe as outras ações (ex.: "reject" da chamada tocando).
	onAction func(chat, key string)
}

const notifIface = "org.freedesktop.Notifications"

func newDesktop(onOpen func(string), onReply func(string, string)) (*desktop, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, err
	}
	d := &desktop{
		conn: conn, obj: conn.Object(notifIface, "/org/freedesktop/Notifications"),
		chatOf: map[uint32]string{}, onOpen: onOpen, onReply: onReply, appIcon: appIconFile(),
	}
	// GNOME e Plasma mostram o ícone do app ao lado da foto; o Noctalia e os
	// outros só a foto, e aí o ícone vai num selo no canto dela.
	var server, vendor, version, spec string
	_ = d.obj.Call(notifIface+".GetServerInformation", 0).Store(&server, &vendor, &version, &spec)
	d.badge = !slices.Contains([]string{"gnome-shell", "plasma"}, strings.ToLower(server))
	var caps []string
	if err := d.obj.Call(notifIface+".GetCapabilities", 0).Store(&caps); err == nil {
		for _, c := range caps {
			if c == "inline-reply" {
				d.reply = true
			}
		}
	}
	for _, member := range []string{"ActionInvoked", "NotificationReplied", "NotificationClosed"} {
		if err := conn.AddMatchSignal(dbus.WithMatchInterface(notifIface), dbus.WithMatchMember(member)); err != nil {
			return nil, err
		}
	}
	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	go d.listen(signals)
	return d, nil
}

func (d *desktop) listen(signals chan *dbus.Signal) {
	for sig := range signals {
		if len(sig.Body) < 2 {
			continue
		}
		id, _ := sig.Body[0].(uint32)
		d.mu.Lock()
		chat := d.chatOf[id]
		d.mu.Unlock()
		if chat == "" {
			continue // notificação de outro programa
		}
		switch sig.Name {
		case notifIface + ".ActionInvoked":
			switch key, _ := sig.Body[1].(string); {
			case key == "default":
				go d.onOpen(chat)
			case key != "" && d.onAction != nil:
				go d.onAction(chat, key)
			}
		case notifIface + ".NotificationReplied":
			if text, _ := sig.Body[1].(string); text != "" {
				go d.onReply(chat, text)
			}
		case notifIface + ".NotificationClosed":
			d.mu.Lock()
			delete(d.chatOf, id)
			d.mu.Unlock()
		}
	}
}

// appIconFile grava o ícone do zapterm no cache e devolve o caminho; se não
// der, o nome dele no tema, que os pacotes instalam.
func appIconFile() string {
	dir, err := paths.AvatarDir()
	if err != nil {
		return "zapterm"
	}
	file := filepath.Join(filepath.Dir(dir), "zapterm.svg")
	if old, err := os.ReadFile(file); err == nil && bytes.Equal(old, packaging.Icon) {
		return file
	}
	if err := paths.WriteAtomic(file, packaging.Icon); err != nil {
		return "zapterm"
	}
	return file
}

// show mostra (ou substitui, se replaces != 0) a notificação de um chat e
// devolve o id dela. photo é a foto (ou as iniciais) de quem mandou; o ícone do
// app vai à parte. extra são pares chave, rótulo de ações a mais; com
// elas não há resposta embutida (a chamada tocando tem "Recusar").
func (d *desktop) show(chat, title, body, photo string, replaces uint32, extra ...string) (uint32, error) {
	actions := append([]string{"default", "Abrir"}, extra...)
	if d.reply && len(extra) == 0 {
		actions = append(actions, "inline-reply", "Responder")
	}
	hints := map[string]dbus.Variant{
		"category":                     dbus.MakeVariant("im.received"),
		"desktop-entry":                dbus.MakeVariant("zapterm"),
		"x-kde-reply-placeholder-text": dbus.MakeVariant("Responder…"),
	}
	if photo != "" {
		if d.badge {
			photo = badgedPhoto(photo)
		}
		hints["image-path"] = dbus.MakeVariant(photo)
	}
	var id uint32
	err := d.obj.Call(notifIface+".Notify", 0, "zapterm", replaces, d.appIcon, title, body, actions, hints, int32(-1)).Store(&id)
	if err != nil {
		return 0, fmt.Errorf("notificação: %w", err)
	}
	d.mu.Lock()
	d.chatOf[id] = chat
	d.mu.Unlock()
	return id, nil
}

// close fecha a notificação (a chamada foi atendida ou recusada).
func (d *desktop) close(id uint32) {
	if id == 0 {
		return
	}
	_ = d.obj.Call(notifIface+".CloseNotification", 0, id).Err
}
