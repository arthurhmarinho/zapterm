// Package demo é um daemon falso, com contatos e conversas inventados, para
// tirar prints e gravar o README sem expor conversas de verdade. Não fala
// com o WhatsApp: responde ao protocolo da TUI com dados fixos.
package demo

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/buildinfo"
	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

const me = "5500000000000@s.whatsapp.net"

var demoNames = map[string]string{
	"5511900000011@s.whatsapp.net": "Lu",
	"5511900000001@s.whatsapp.net": "Marina Alves",
	"5511900000010@s.whatsapp.net": "Rafa",
}

type server struct {
	pins     map[string][]string // chat → fixadas (a mais nova primeiro)
	lastSent ipc.Request         // para os testes conferirem o que a TUI mandou
	srv      *ipc.Server
	mu       sync.Mutex
	chats    []ipc.Chat
	msgs     map[string][]ipc.Message
	me       *ipc.Me            // tela "Eu"
	group    *ipc.GroupSettings // permissões do grupo da trilha
	stories  []ipc.Message      // status de mentira
	pairing  bool               // simula o daemon sem sessão (tela de login)
	pair     ipc.PairInfo
}

// fakeQR tem o tamanho de um QR de pareamento de verdade, mas não pareia nada.
var fakeQR = "2@" + strings.Repeat("DEMOzapterm", 6) + ",aGVsbG8gZGVtbyB6YXB0ZXJtIGZha2UgcXIgY29kZQ==," +
	"bm90IGEgcmVhbCBwYWlyaW5nIGtleSBhdCBhbGwhISE=,ZGVtby1vbmx5"

// ServeLogin é Serve para a tela de login: o daemon de mentira começa sem
// sessão ("pairing"), responde OpPairPhone com um código inventado e, uns
// segundos depois de pedido o código, "pareia" e abre as conversas de
// demonstração. Nada sai do computador.
func ServeLogin(path string) (*ipc.Server, error) {
	return serve(path, true)
}

// Serve abre o socket do modo demonstração e responde em segundo plano.
func Serve(path string) (*ipc.Server, error) { return serve(path, false) }

func serve(path string, pairing bool) (*ipc.Server, error) {
	d := &server{pairing: pairing, pair: ipc.PairInfo{QR: fakeQR}}
	d.seed(time.Now())
	srv, err := ipc.Listen(path, d.handle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return nil, err
	}
	d.srv = srv
	servers[srv] = d
	go srv.Serve()
	return srv, nil
}

func (d *server) handle(_ uint64, req ipc.Request) (any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch req.Op {
	case ipc.OpHello: // mesma versão da TUI: o demo nunca é "reiniciado"
		return ipc.Hello{Version: buildinfo.V(), Proto: ipc.ProtoVersion, PID: os.Getpid()}, nil
	case ipc.OpStatus:
		if d.pairing {
			p := d.pair
			return ipc.Status{State: "pairing", Pair: &p}, nil
		}
		return ipc.Status{State: "online", Me: me, Name: "Você (demonstração)"}, nil
	case ipc.OpPairPhone:
		d.lastSent = req
		if !d.pairing {
			return nil, errors.New("este computador já está conectado")
		}
		d.pair.Code = "DEMO-1234"
		p := d.pair
		go d.srv.Broadcast(ipc.EvStatus, ipc.Status{State: "pairing", Pair: &p})
		time.AfterFunc(6*time.Second, func() { // "digitou o código no celular"
			d.mu.Lock()
			d.pairing = false
			d.mu.Unlock()
			d.srv.Broadcast(ipc.EvStatus, ipc.Status{State: "online", Me: me, Name: "Você (demonstração)"})
		})
		return d.pair.Code, nil
	case ipc.OpChats:
		return d.chats, nil
	case ipc.OpMessages:
		all := d.msgs[req.Chat]
		out := []ipc.Message{}
		for _, m := range all {
			if (req.Before == 0 && req.After == 0) || (req.Before > 0 && m.TS < req.Before) || (req.After > 0 && m.TS > req.After) {
				out = append(out, m)
			}
		}
		return out, nil
	case ipc.OpSearch:
		q := strings.ToLower(req.Text)
		hits := []ipc.SearchHit{}
		for _, c := range d.chats {
			if req.Chat != "" && c.JID != req.Chat {
				continue
			}
			for _, m := range d.msgs[c.JID] {
				if m.Kind == "text" && strings.Contains(strings.ToLower(m.Text), q) {
					// Do mais novo ao mais antigo, como o daemon.
					hits = append([]ipc.SearchHit{{Chat: c, Message: m}}, hits...)
				}
			}
		}
		return hits, nil
	case ipc.OpRead:
		for i := range d.chats {
			if d.chats[i].JID == req.Chat {
				d.chats[i].Unread = 0
				go d.srv.Broadcast(ipc.EvChat, d.chats[i])
			}
		}
		return nil, nil
	case ipc.OpSend:
		// Enviar funciona dentro da demonstração: a mensagem aparece com ✓✓.
		// Como o daemon real: "@<número>" marcado vira o nome, entre isolantes.
		text := req.Text
		for _, j := range req.Mentions {
			user, _, _ := strings.Cut(j, "@")
			text = strings.ReplaceAll(text, "@"+user, "@\u2068"+demoNames[j]+"\u2069")
		}
		m := ipc.Message{ID: time.Now().Format("150405.000"), Chat: req.Chat, Sender: me, SenderName: "você",
			FromMe: true, TS: time.Now().UnixMilli(), Kind: "text", Text: text, Status: 2}
		if req.MsgID != "" {
			m.ID = req.MsgID
		}
		d.lastSent = req
		d.msgs[req.Chat] = append(d.msgs[req.Chat], m)
		for i := range d.chats {
			if d.chats[i].JID == req.Chat {
				d.chats[i].LastText, d.chats[i].LastTS, d.chats[i].LastStatus = "você: "+req.Text, m.TS, 2
				go d.srv.Broadcast(ipc.EvChat, d.chats[i])
			}
		}
		go d.srv.Broadcast(ipc.EvMessage, m)
		return m, nil
	case ipc.OpPollVote, ipc.OpEventRSVP:
		d.lastSent = req
		return nil, nil
	case ipc.OpSendFile:
		if req.Path == "" {
			return nil, errors.New("nenhum arquivo para enviar")
		}
		d.lastSent = req // a demonstração só anota; nada sai daqui
		return nil, nil
	case ipc.OpSendPoll, ipc.OpSendEvent, ipc.OpSendContact, ipc.OpSendAlbum:
		d.lastSent = req
		return nil, nil
	case ipc.OpAmAdmin:
		return strings.HasSuffix(req.Chat, "@g.us"), nil
	case ipc.OpCalls: // ninguém liga na demonstração
		return []ipc.Call{}, nil
	case ipc.OpGroupState: // Vendas e trocas: só admins escrevem
		return ipc.GroupState{Announce: req.Chat == "120000000000000005@g.us"}, nil
	case ipc.OpContacts:
		return []ipc.Chat{
			{JID: "5511900000021@s.whatsapp.net", Name: "Tia Lúcia", Kind: "dm", LastStatus: -1},
			{JID: "5511900000022@s.whatsapp.net", Name: "Mário Encanador", Kind: "dm", LastStatus: -1},
		}, nil
	case ipc.OpGroupByLink:
		return ipc.GroupPreview{Name: "Corrida de domingo", Topic: "5 km no parque", Members: 42, JID: "120000000000000009@g.us"}, nil
	case ipc.OpJoinLink:
		d.lastSent = req
		return "120000000000000009@g.us", nil
	case ipc.OpGroupMember:
		d.lastSent = req
		return nil, nil
	case ipc.OpNewGroup:
		d.lastSent = req
		jid := "120000000000000077@g.us"
		d.chats = append([]ipc.Chat{{JID: jid, Name: req.Text, Kind: "group", IsGroup: true, LastStatus: -1}}, d.chats...)
		return jid, nil
	case ipc.OpGroupSet:
		d.lastSent = req
		if d.group != nil && len(req.Options) == 1 {
			on := req.Options[0] == "1"
			switch req.Text {
			case "announce":
				d.group.Announce = on
			case "locked":
				d.group.Locked = on
			case "approval":
				d.group.Approval = on
			case "addmode":
				d.group.AdminAdd = req.Options[0] == "admin"
			}
		}
		return nil, nil
	case ipc.OpGroupReqs:
		return []ipc.ProfileMember{{Name: "Caio", JID: "5511900000009@s.whatsapp.net", Raw: "100000000000009@lid"}}, nil
	case ipc.OpInviteLink:
		return "https://chat.whatsapp.com/DEMONSTRACAO", nil
	case ipc.OpForward:
		d.lastSent = req
		return nil, nil
	case ipc.OpMsgInfo:
		if req.Chat == "status@broadcast" {
			now := time.Now()
			return ipc.MsgInfo{FromMe: true, Read: []ipc.Who{
				{Name: "Marina Alves", TS: now.Add(-20 * time.Minute).UnixMilli()},
				{Name: "Bia Costa", TS: now.Add(-5 * time.Minute).UnixMilli()}}}, nil
		}
		return ipc.MsgInfo{FromMe: true, Read: []ipc.Who{{Name: "Marina Alves", TS: time.Now().UnixMilli()}},
			Reactions: []ipc.Who{{Name: "Marina Alves", Emoji: "👍"}}}, nil
	case ipc.OpPin:
		if d.pins == nil {
			d.pins = map[string][]string{}
		}
		var keep []string
		for _, id := range d.pins[req.Chat] {
			if id != req.Msg {
				keep = append(keep, id)
			}
		}
		if req.Seconds > 0 {
			keep = append([]string{req.Msg}, keep...)
		}
		d.pins[req.Chat] = keep
		go d.srv.Broadcast(ipc.EvPins, req.Chat)
		return nil, nil
	case ipc.OpPins:
		out := []ipc.Message{}
		for _, id := range d.pins[req.Chat] {
			for _, m := range d.msgs[req.Chat] {
				if m.ID == id {
					out = append(out, m)
				}
			}
		}
		return out, nil
	case ipc.OpStar:
		for i, m := range d.msgs[req.Chat] {
			if m.ID == req.Msg {
				d.msgs[req.Chat][i].Starred = req.Text == "1"
				go d.srv.Broadcast(ipc.EvUpdate, d.msgs[req.Chat][i])
			}
		}
		return nil, nil
	case ipc.OpStarred:
		hits := []ipc.SearchHit{}
		for _, c := range d.chats {
			for _, m := range d.msgs[c.JID] {
				if m.Starred {
					hits = append(hits, ipc.SearchHit{Chat: c, Message: m})
				}
			}
		}
		return hits, nil
	case ipc.OpTranscribe:
		for i, x := range d.msgs[req.Chat] {
			if x.ID == req.Msg && x.Kind == "audio" {
				d.msgs[req.Chat][i].Transcript = "Pessoal, saio às seis da portaria, levem lanterna."
				return d.msgs[req.Chat][i].Transcript, nil
			}
		}
		return nil, errors.New("só dá para transcrever áudio")
	case ipc.OpChannelDir:
		return []ipc.Channel{
			{JID: "1@newsletter", Name: "Notícias do Bairro", Subscribers: 1200, Verified: true},
			{JID: "2@newsletter", Name: "Receitas da Vó", Description: "bolos e pães", Subscribers: 85000},
		}, nil
	case ipc.OpFollow, ipc.OpNewChannel:
		d.lastSent = req
		if req.Op == ipc.OpNewChannel {
			return "9@newsletter", nil
		}
		return nil, nil
	case ipc.OpStatuses:
		return d.statusList(), nil
	case ipc.OpViewStatus:
		for i := range d.stories {
			if slices.Contains(req.Options, d.stories[i].ID) {
				d.stories[i].Status = 3
			}
		}
		go d.srv.Broadcast(ipc.EvStatuses, nil)
		return nil, nil
	case ipc.OpAudience:
		return ipc.Audience{Kind: "contacts", Count: 4}, nil
	case ipc.OpPostStatus: // nada sai daqui: o "publicado" só aparece na lista
		d.lastSent = req
		x := ipc.Message{ID: "meu" + time.Now().Format("150405.000"), Chat: "status@broadcast", Sender: me, SenderName: "você",
			FromMe: true, TS: time.Now().UnixMilli(), Kind: "text", Text: req.Text, BgArgb: 0xFF128C7E, TextArgb: 0xFFFFFFFF}
		if req.Path != "" {
			x.Kind, x.Text, x.BgArgb = "image", strings.TrimSpace("[imagem] "+req.Text), 0
			x.Media = demoPhoto()
		}
		d.stories = append(d.stories, x)
		go d.srv.Broadcast(ipc.EvStatuses, nil)
		return nil, nil
	case ipc.OpDelStatus:
		d.lastSent = req
		d.stories = slices.DeleteFunc(d.stories, func(x ipc.Message) bool { return x.FromMe && x.ID == req.Msg })
		go d.srv.Broadcast(ipc.EvStatuses, nil)
		return nil, nil
	case ipc.OpSubGroups:
		if req.Chat != "120000000000000003@g.us" {
			return nil, errors.New("este grupo não é de uma comunidade")
		}
		return []ipc.SubGroup{{JID: "120000000000000091@g.us", Name: "Letras", Announce: true},
			{JID: "120000000000000003@g.us", Name: "Clube do livro 📚", Joined: true},
			{JID: "120000000000000092@g.us", Name: "Poesia"}}, nil
	case ipc.OpLists:
		out := []ipc.List{{ID: "1", Name: "Favoritas", Type: 3}, {ID: "7", Name: "Trabalho", Type: 5}}
		for i := range out {
			for _, c := range d.chats {
				if slices.Contains(c.Lists, out[i].ID) {
					out[i].Count++
				}
			}
		}
		return out, nil
	case ipc.OpMe:
		if d.me == nil {
			d.me = &ipc.Me{JID: "5511900000000@s.whatsapp.net", Phone: "+5511900000000", Name: "Você (demonstração)",
				About: "no terminal", Photo: demoPhoto(), Privacy: map[string]string{"last": "contacts", "online": "all", "profile": "all",
					"status": "contacts", "readreceipts": "all", "groupadd": "contacts", "calladd": "all"}}
		}
		return d.me, nil
	case ipc.OpLogout:
		// Só simula: anota o pedido e mostra o que o daemon de verdade
		// faria (sai, e o próximo sobe sem sessão, na tela de login).
		d.lastSent = req
		d.pairing, d.pair = true, ipc.PairInfo{QR: fakeQR}
		go func() {
			d.srv.Broadcast(ipc.EvStatus, ipc.Status{State: "logged_out", Me: me, Name: "Você (demonstração)"})
			time.Sleep(700 * time.Millisecond)
			p := ipc.PairInfo{QR: fakeQR}
			d.srv.Broadcast(ipc.EvStatus, ipc.Status{State: "pairing", Pair: &p})
		}()
		return nil, nil
	case ipc.OpSetMe:
		if d.me != nil && len(req.Options) == 1 {
			switch k := req.Text; {
			case k == "name":
				d.me.Name = req.Options[0]
			case k == "about":
				d.me.About = req.Options[0]
			case k == "photo":
				if d.me.Photo = nil; req.Options[0] != "" {
					d.me.Photo = demoPhoto()
				}
			case strings.HasPrefix(k, "privacy:"):
				d.me.Privacy[strings.TrimPrefix(k, "privacy:")] = req.Options[0]
			}
		}
		return nil, nil
	case ipc.OpRefetch:
		return nil, nil // sem celular na demonstração
	case ipc.OpGallery:
		kinds := map[string]string{"fotos": "image", "videos": "video", "docs": "document", "audios": "audio"}
		page := ipc.GalleryPage{Items: []ipc.Message{}, Counts: map[string]int{}}
		var src []ipc.Message
		for _, c := range d.chats {
			if req.Chat == "" || c.JID == req.Chat { // "" = central de mídia
				src = append(src, d.msgs[c.JID]...)
			}
		}
		sort.SliceStable(src, func(i, j int) bool { return src[i].TS < src[j].TS })
		for _, m := range src {
			for tab, k := range kinds {
				if m.Kind == k {
					page.Counts[tab]++
				}
			}
			if strings.Contains(m.Text, "https://") && m.Kind == "text" {
				page.Counts["links"]++
				if req.Text == "links" {
					page.Items = append([]ipc.Message{m}, page.Items...)
				}
			}
			if m.Kind == kinds[req.Text] {
				page.Items = append([]ipc.Message{m}, page.Items...)
			}
		}
		return page, nil
	case ipc.OpProfile:
		for _, c := range d.chats {
			if c.JID != req.Chat {
				continue
			}
			p := ipc.Profile{JID: c.JID, Name: c.Name, Kind: c.Kind, Media: []ipc.Message{}}
			if c.Kind == "group" {
				p.About, p.MemberCount = "Trilhas leves aos sábados. Levar água!", 3
				p.Members = []ipc.ProfileMember{
					{Name: "Rafa", Admin: true, JID: "5511900000005@s.whatsapp.net", Raw: "100000000000005@lid"},
					{Name: "Lu", JID: "5511900000006@s.whatsapp.net", Raw: "100000000000006@lid"},
					{Name: "Marina Alves", JID: "5511900000001@s.whatsapp.net", Raw: "100000000000001@lid"}}
				p.IAmAdmin = true
				if d.group == nil {
					d.group = &ipc.GroupSettings{}
				}
				g := *d.group
				p.Group = &g
			} else {
				p.Phone, p.About = "+"+strings.Split(c.JID, "@")[0], "Disponível"
			}
			return p, nil
		}
		return nil, errors.New("chat não encontrado")
	case ipc.OpChatAction:
		d.lastSent = req
		for i := range d.chats {
			c := &d.chats[i]
			if c.JID != req.Chat {
				continue
			}
			switch req.Text {
			case "pin", "unpin":
				c.Pinned = req.Text == "pin"
			case "archive", "unarchive":
				c.Archived = req.Text == "archive"
			case "block", "unblock":
				c.Blocked = req.Text == "block"
			case "unmute":
				c.Muted = false
			case "mute8h", "mute1w", "muteforever":
				c.Muted = true
			case "read":
				c.Unread = 0
			}
			if rest, ok := strings.CutPrefix(req.Text, "list:"); ok {
				id, on, _ := strings.Cut(rest, ":")
				c.Lists = slices.DeleteFunc(c.Lists, func(x string) bool { return x == id })
				if on == "1" {
					c.Lists = append(c.Lists, id)
				}
			}
			go d.srv.Broadcast(ipc.EvChat, *c)
		}
		return nil, nil
	case ipc.OpMembers:
		if req.Chat == "120000000000000001@g.us" {
			return []ipc.Member{
				{JID: "5511900000011@s.whatsapp.net", Name: "Lu"},
				{JID: "5511900000001@s.whatsapp.net", Name: "Marina Alves"},
				{JID: "5511900000010@s.whatsapp.net", Name: "Rafa"},
			}, nil
		}
		return []ipc.Member{}, nil
	case ipc.OpViewing, ipc.OpTyping, ipc.OpAvatar:
		return nil, nil // sem foto: a TUI desenha as iniciais
	case ipc.OpStickers:
		return ipc.StickerPage{Stickers: []ipc.Sticker{}, Next: -1}, nil
	}
	return nil, errors.New("indisponível no modo demonstração")
}

// statusList devolve uma cópia: a TUI mexe na dela.
func (d *server) statusList() []ipc.Message {
	out := slices.Clone(d.stories)
	for i := range out {
		if out[i].Kind == "image" && out[i].Media == nil {
			out[i].Media = demoPhoto()
		}
		if out[i].Kind == "video" {
			out[i].Thumb = demoPhoto()
		}
	}
	return out
}

// demoStories: quatro pessoas (foto, texto colorido, vídeo, um visto) e o seu.
func demoStories(at func(int) int64) []ipc.Message {
	const (
		marina = "5511900000001@s.whatsapp.net"
		diego  = "5511900000002@s.whatsapp.net"
		bia    = "5511900000003@s.whatsapp.net"
		ze     = "5511900000004@s.whatsapp.net"
	)
	out := []ipc.Message{
		{ID: "st1", Sender: diego, SenderName: "Diego Rocha", TS: at(200), Kind: "text", Text: "Dia de praia ☀️", Status: 3,
			BgArgb: 0xFFFFD279, TextArgb: 0xFFFFFFFF},
		{ID: "st2", Sender: marina, SenderName: "Marina Alves", TS: at(30), Kind: "text", Text: "Exposição nova no museu!",
			BgArgb: 0xFF7F66FF, TextArgb: 0xFFFFFFFF},
		{ID: "st3", Sender: marina, SenderName: "Marina Alves", TS: at(10), Kind: "image", Text: "[imagem] a entrada", HasRaw: true},
		{ID: "st4", Sender: bia, SenderName: "Bia Costa", TS: at(55), Kind: "video", Text: "[vídeo 0:14] show de ontem"},
		{ID: "st5", Sender: ze, SenderName: "Oficina do Zé", TS: at(400), Kind: "text", Text: "Aberto até as 18h", Status: 3, StatusMuted: true},
		{ID: "st0", Sender: me, SenderName: "você", FromMe: true, TS: at(90), Kind: "text", Text: "café e código",
			BgArgb: 0xFF128C7E, TextArgb: 0xFFFFFFFF, Views: 2},
	}
	for i := range out {
		out[i].Chat = "status@broadcast"
	}
	return out
}

// demoPhoto desenha uma foto de perfil de mentira (um degradê com um círculo)
// num arquivo temporário; nenhuma foto de verdade é usada.
func demoPhoto() *ipc.Media {
	path := filepath.Join(os.TempDir(), "zapterm-demo-photo.png")
	const n = 256
	if _, err := os.Stat(path); err != nil {
		img := image.NewRGBA(image.Rect(0, 0, n, n))
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				c := color.RGBA{uint8(40 + y/2), uint8(120 + x/3), uint8(200 - y/3), 255}
				if dx, dy := x-n/2, y-n/2; dx*dx+dy*dy < 70*70 {
					c = color.RGBA{250, 250, 245, 255}
				}
				img.Set(x, y, c)
			}
		}
		var buf bytes.Buffer
		if png.Encode(&buf, img) != nil || os.WriteFile(path, buf.Bytes(), 0o600) != nil {
			return nil
		}
	}
	return &ipc.Media{Path: path, Preview: path, Width: n, Height: n, Mime: "image/png"}
}

func (d *server) seed(now time.Time) {
	at := func(minAgo int) int64 { return now.Add(-time.Duration(minAgo) * time.Minute).UnixMilli() }
	d.chats = []ipc.Chat{
		{JID: "5511900000001@s.whatsapp.net", Name: "Marina Alves", Kind: "dm", Pinned: true, LastTS: at(3), LastText: "você: fechado, te vejo lá!", LastStatus: 3, Lists: []string{"1"}},
		{JID: "120000000000000001@g.us", Name: "Trilha de sábado 🥾", Kind: "group", IsGroup: true, LastTS: at(9), LastText: "Rafa: alguém leva protetor?", Unread: 4, LastStatus: -1},
		{JID: "5511900000002@s.whatsapp.net", Name: "Diego Rocha", Kind: "dm", LastTS: at(42), LastText: "[áudio 0:18]", Unread: 1, LastStatus: -1},
		{JID: "120000000000000002@g.us", Name: "Família", Kind: "group", IsGroup: true, Muted: true, LastTS: at(95), LastText: "Mãe: [imagem] olha o bolo", Unread: 12, LastStatus: -1},
		{JID: "5511900000003@s.whatsapp.net", Name: "Bia Costa", Kind: "dm", LastTS: at(60 * 20), LastText: "você: valeu demais!", LastStatus: 2},
		{JID: "120000000000000003@g.us", Name: "Clube do livro 📚", Kind: "group", IsGroup: true, LastTS: at(60 * 26), LastText: "Lu: próximo é Duna", LastStatus: -1,
			Community: "Letras", CommunityJID: "120000000000000090@g.us"},
		{JID: "5511900000004@s.whatsapp.net", Name: "Oficina do Zé", Kind: "dm", LastTS: at(60 * 50), LastText: "[documento: orcamento.pdf]", LastStatus: -1, Lists: []string{"7"}},
		{JID: "120000000000000004@newsletter", Name: "Notícias do Bairro", Kind: "channel", LastTS: at(60 * 3), LastText: "Feira de domingo confirmada", Unread: 2, LastStatus: -1},
		{JID: "120000000000000005@g.us", Name: "Vendas e trocas", Kind: "group", IsGroup: true, Archived: true, Muted: true, LastTS: at(30), LastText: "[imagem] bicicleta aro 29", Unread: 31, LastStatus: -1},
	}

	d.stories = demoStories(at)
	marina, trilha := d.chats[0].JID, d.chats[1].JID
	rafa, lu := "5511900000010@s.whatsapp.net", "5511900000011@s.whatsapp.net"
	d.msgs = map[string][]ipc.Message{
		marina: {
			{ID: "m1", Chat: marina, Sender: marina, SenderName: "Marina Alves", TS: at(60 * 25), Kind: "text", Text: "Oi! Você vai na *exposição* amanhã? A programação tá em https://museu.exemplo.org/agenda"},
			{ID: "m2", Chat: marina, Sender: me, SenderName: "você", FromMe: true, TS: at(60 * 24), Kind: "text", Text: "Vou sim! Que horas você chega?", Status: 3},
			{ID: "m3", Chat: marina, Sender: marina, SenderName: "Marina Alves", TS: at(20), Kind: "text", Text: "Umas 15h. Dá pra gente almoçar antes",
				Reactions: []ipc.Reaction{{Emoji: "👍", Count: 1, Mine: true}}},
			{ID: "m4", Chat: marina, Sender: me, SenderName: "você", FromMe: true, TS: at(15), Kind: "text", Text: "Perfeito, conheço um lugar _ótimo_ perto do museu", Edited: true, Status: 3},
			{ID: "m5", Chat: marina, Sender: marina, SenderName: "Marina Alves", TS: at(8), Kind: "revoked"},
			{ID: "m6", Chat: marina, Sender: marina, SenderName: "Marina Alves", TS: at(5), Kind: "text", Text: "Manda o endereço?"},
			{ID: "m7", Chat: marina, Sender: me, SenderName: "você", FromMe: true, TS: at(3), Kind: "text", Text: "fechado, te vejo lá!", Status: 3,
				Quote: &ipc.Quote{ID: "m6", Sender: marina, SenderName: "Marina Alves", Text: "Manda o endereço?"}},
		},
		trilha: {
			{ID: "t1", Chat: trilha, Sender: rafa, SenderName: "Rafa", TS: at(70), Kind: "text", Text: "Bora confirmar quem vai sábado?"},
			{ID: "t2", Chat: trilha, Sender: lu, SenderName: "Lu", TS: at(65), Kind: "text", Text: "Eu vou! Levo o lanche",
				Reactions: []ipc.Reaction{{Emoji: "❤️", Count: 3}, {Emoji: "😂", Count: 1}}},
			{ID: "t3", Chat: trilha, Sender: me, SenderName: "você", FromMe: true, TS: at(40), Kind: "text", Text: "Tô dentro, saio às 6h", Status: 2},
			{ID: "t4", Chat: trilha, Sender: rafa, SenderName: "Rafa", TS: at(12), Kind: "audio", Text: "[áudio 0:24]", HasRaw: true},
			{ID: "t5", Chat: trilha, Sender: rafa, SenderName: "Rafa", TS: at(11), Kind: "other", Text: "[evento: Trilha do Pico]",
				Card: &ipc.Card{Type: "event", Title: "Trilha do Pico", Lines: []string{"🕒 sáb, 22/11 às 06:00", "📍 Portaria do parque", "Levem água e lanche"},
					Voters: 3, Options: []ipc.CardOption{{Name: "Vou", Votes: 2}, {Name: "Talvez", Votes: 1}, {Name: "Não vou"}}}},
			{ID: "t6", Chat: trilha, Sender: lu, SenderName: "Lu", TS: at(10), Kind: "other", Text: "[enquete: Carona?]",
				Card: &ipc.Card{Type: "poll", Title: "Quem precisa de carona?", Voters: 3, Options: []ipc.CardOption{
					{Name: "Eu", Votes: 1}, {Name: "Vou de ônibus", Votes: 0}, {Name: "Tenho carro", Votes: 2}}}},
			{ID: "t7", Chat: trilha, Sender: lu, SenderName: "Lu", TS: at(10), Kind: "other", Text: "[localização]", Forwarded: true,
				Card: &ipc.Card{Type: "location", Title: "Portaria do parque", Lines: []string{"Estrada do Pico, km 3"},
					URL: "https://www.openstreetmap.org/?mlat=-5.8&mlon=-35.2#map=17/-5.8/-35.2"}},
			{ID: "t8", Chat: trilha, Sender: rafa, SenderName: "Rafa", TS: at(9), Kind: "text", Text: "levar:\n* protetor\n* boné\n> alguém leva protetor?"},
		},
	}
}

// LastSent é o último pedido de envio recebido (para testes).
func LastSent(srv *ipc.Server) ipc.Request { return servers[srv].lastSent }

var servers = map[*ipc.Server]*server{}
