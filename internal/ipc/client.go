package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// Client é o lado da TUI. Call é síncrono; eventos chegam em Events().
type Client struct {
	c       net.Conn
	enc     *json.Encoder
	encMu   sync.Mutex
	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan Frame
	events  chan Frame
	closed  chan struct{}
}

var (
	ErrClosed  = errors.New("conexão com o daemon fechada")
	ErrTimeout = errors.New("daemon não respondeu a tempo")
)

// Uncertain diz se o erro deixa em dúvida se o pedido foi feito.
func Uncertain(err error) bool {
	return errors.Is(err, ErrClosed) || errors.Is(err, ErrTimeout) || err != nil && strings.HasPrefix(err.Error(), UnconfirmedPrefix)
}

func Dial(path string) (*Client, error) {
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, err
	}
	cl := &Client{
		c:       c,
		enc:     json.NewEncoder(c),
		pending: map[int64]chan Frame{},
		events:  make(chan Frame, 1024),
		closed:  make(chan struct{}),
	}
	go cl.loop()
	return cl, nil
}

func (cl *Client) Events() <-chan Frame { return cl.events }
func (cl *Client) Close() error         { return cl.c.Close() }

// Call manda o pedido e decodifica a resposta em out (pode ser nil).
func (cl *Client) Call(req Request, out any) error {
	req.ID = cl.nextID.Add(1)
	ch := make(chan Frame, 1)
	cl.mu.Lock()
	cl.pending[req.ID] = ch
	cl.mu.Unlock()
	defer func() {
		cl.mu.Lock()
		delete(cl.pending, req.ID)
		cl.mu.Unlock()
	}()

	cl.encMu.Lock()
	err := cl.enc.Encode(req)
	cl.encMu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrClosed, err)
	}

	select {
	case f := <-ch:
		return f.into(out)
	case <-cl.closed:
		// A resposta pode ter chegado junto com a queda.
		select {
		case f := <-ch:
			return f.into(out)
		default:
		}
		return ErrClosed
	case <-time.After(callTimeout(req.Op)):
		return ErrTimeout
	}
}

// into decodifica a resposta em out (pode ser nil).
func (f Frame) into(out any) error {
	if f.Error != "" {
		return errors.New(f.Error)
	}
	if out != nil && len(f.Data) > 0 {
		return json.Unmarshal(f.Data, out)
	}
	return nil
}

// Hello pergunta a versão ao daemon. Um daemon anterior à OpHello responde com
// erro de operação desconhecida (ver daemonctl.IsLegacy).
func (cl *Client) Hello() (Hello, error) {
	var h Hello
	err := cl.Call(Request{Op: OpHello}, &h)
	return h, err
}

// PeerPID devolve o PID de quem está do outro lado do socket (SO_PEERCRED).
func (cl *Client) PeerPID() (int, error) {
	uc, ok := cl.c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("não é um socket unix")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var serr error
	if err := raw.Control(func(fd uintptr) {
		cred, serr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if serr != nil {
		return 0, serr
	}
	return int(cred.Pid), nil
}

func callTimeout(op string) time.Duration {
	switch op {
	case OpHello:
		return 2 * time.Second
	case OpShutdown:
		return 5 * time.Second
	case OpSendAlbum:
		return 16 * time.Minute // o daemon desiste em 15
	case OpSendFile, OpPostStatus, OpTranscribe:
		return 11 * time.Minute // upload grande; transcrição de áudio longo na CPU
	case OpMedia, OpSendImage, OpStickers, OpSendSticker, OpSendAudio, OpForward:
		return 4 * time.Minute
	case OpAvatar:
		return 3 * time.Minute
	}
	return 30 * time.Second
}

func (cl *Client) loop() {
	defer close(cl.closed)
	defer close(cl.events)
	sc := bufio.NewScanner(cl.c)
	sc.Buffer(make([]byte, 64*1024), 16<<20) // lista de chats pode ser grande
	for sc.Scan() {
		var f Frame
		if err := json.Unmarshal(sc.Bytes(), &f); err != nil {
			continue
		}
		if f.Event != "" {
			select {
			case cl.events <- f:
			default:
				// Perder um evento deixaria a tela velha sem aviso: fecha a
				// conexão, e a TUI reconecta e recarrega tudo.
				cl.c.Close()
				return
			}
			continue
		}
		cl.mu.Lock()
		ch := cl.pending[f.ID]
		cl.mu.Unlock()
		if ch != nil {
			ch <- f
		}
	}
}
