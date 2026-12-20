package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"
)

// Handler responde a um pedido. conn identifica a conexão (uma por TUI
// aberta). O valor devolvido vira Frame.Data.
type Handler func(conn uint64, req Request) (any, error)

// Server aceita várias TUIs ao mesmo tempo e faz broadcast dos eventos.
type Server struct {
	ln       net.Listener
	path     string
	origInfo os.FileInfo
	handle   Handler
	log      *slog.Logger
	mu       sync.Mutex
	clients  map[*conn]struct{}
	lastID   uint64

	qmu    sync.Mutex
	queues map[string][]func() // envios de texto à espera, por conversa

	fmu      sync.Mutex
	inflight int           // pedidos aceitos e ainda sem resposta
	closing  bool          // Shutdown pedido: não aceita pedido novo
	idle     chan struct{} // fechado quando inflight chega a zero durante o Shutdown

	// OnClose é chamado (em goroutine própria) quando uma TUI desconecta.
	OnClose func(conn uint64)
}

type conn struct {
	id  uint64
	c   net.Conn
	out chan Frame
}

// Listen abre o socket. Se já houver um daemon respondendo, falha; se o
// arquivo sobrou de um daemon morto, remove e segue.
func Listen(path string, h Handler, log *slog.Logger) (*Server, error) {
	if c, err := net.DialTimeout("unix", path, 300*time.Millisecond); err == nil {
		c.Close()
		return nil, fmt.Errorf("já existe um daemon em %s", path)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	origInfo, err := os.Stat(path)
	if err != nil {
		ln.Close()
		return nil, err
	}
	return &Server{ln: ln, path: path, origInfo: origInfo, handle: h, log: log, clients: map[*conn]struct{}{}}, nil
}

// SocketAlive verifica se o arquivo do socket no disco ainda é o mesmo inode
// criado por Listen (detecta remoção ou substituição do socket).
func (s *Server) SocketAlive() bool {
	cur, err := os.Stat(s.path)
	return err == nil && os.SameFile(s.origInfo, cur)
}

func (s *Server) Serve() error {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		s.mu.Lock()
		s.lastID++
		cc := &conn{id: s.lastID, c: c, out: make(chan Frame, 1024)}
		s.clients[cc] = struct{}{}
		s.mu.Unlock()
		go s.writer(cc)
		go s.reader(cc)
	}
}

func (s *Server) Close() error { return s.ln.Close() }

// ErrShuttingDown é a resposta a um pedido que chega depois do Shutdown.
var ErrShuttingDown = errors.New("o daemon está encerrando; tente de novo em instantes")

// begin conta um pedido em andamento; false se o servidor já está encerrando.
func (s *Server) begin() bool {
	s.fmu.Lock()
	defer s.fmu.Unlock()
	if s.closing {
		return false
	}
	s.inflight++
	return true
}

func (s *Server) end() {
	s.fmu.Lock()
	defer s.fmu.Unlock()
	s.inflight--
	if s.inflight == 0 && s.idle != nil {
		close(s.idle)
		s.idle = nil
	}
}

// Shutdown recusa os pedidos novos e espera, por até wait, os que já estavam em
// andamento (um envio no meio não pode ser cortado pela desconexão). Devolve
// false se algum ainda não tinha acabado.
func (s *Server) Shutdown(wait time.Duration) bool {
	s.fmu.Lock()
	s.closing = true
	if s.inflight == 0 {
		s.fmu.Unlock()
		return true
	}
	if s.idle == nil {
		s.idle = make(chan struct{})
	}
	idle := s.idle
	s.fmu.Unlock()
	select {
	case <-idle:
		return true
	case <-time.After(wait):
		return false
	}
}

// Clients diz quantas TUIs estão conectadas.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// Broadcast manda um evento para todas as TUIs conectadas. Cliente lento
// demais (fila cheia) é desconectado em vez de travar o daemon.
func (s *Server) Broadcast(event string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		s.log.Error("broadcast", "err", err)
		return
	}
	f := Frame{Event: event, Data: raw}
	s.mu.Lock()
	defer s.mu.Unlock()
	for cc := range s.clients {
		select {
		case cc.out <- f:
		default:
			s.log.Warn("cliente lento, desconectando")
			s.drop(cc)
		}
	}
}

// drop exige s.mu travado.
func (s *Server) drop(cc *conn) {
	if _, ok := s.clients[cc]; !ok {
		return
	}
	delete(s.clients, cc)
	close(cc.out)
	cc.c.Close()
	if s.OnClose != nil {
		go s.OnClose(cc.id)
	}
}

func (s *Server) writer(cc *conn) {
	enc := json.NewEncoder(cc.c)
	for f := range cc.out {
		if err := enc.Encode(f); err != nil {
			s.mu.Lock()
			s.drop(cc)
			s.mu.Unlock()
			return
		}
	}
}

func (s *Server) reader(cc *conn) {
	defer func() {
		s.mu.Lock()
		s.drop(cc)
		s.mu.Unlock()
	}()
	sc := bufio.NewScanner(cc.c)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var req Request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			s.reply(cc, Frame{Error: "json inválido: " + err.Error()})
			continue
		}
		if !s.begin() {
			s.reply(cc, Frame{ID: req.ID, Error: ErrShuttingDown.Error()})
			continue
		}
		// Cada pedido roda em goroutine própria: um send lento não pode
		// segurar a listagem de chats. Menos os textos da mesma conversa, que
		// vão um de cada vez, na ordem em que chegaram (a fila começa aqui, no
		// leitor: dentro da goroutine a ordem já seria outra).
		run := func() {
			defer s.end()
			f := Frame{ID: req.ID}
			data, err := s.handle(cc.id, req)
			if err != nil {
				f.Error = err.Error()
			} else if data != nil {
				f.Data, err = json.Marshal(data)
				if err != nil {
					f.Error = err.Error()
				}
			}
			s.reply(cc, f)
		}
		if req.Op == OpSend {
			s.enqueue(req.Chat, run)
		} else {
			go run()
		}
	}
}

// enqueue põe o trabalho no fim da fila da conversa. A fila não depende da
// conexão: o que foi aceito vai até o fim, mesmo que a TUI feche.
func (s *Server) enqueue(chat string, run func()) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	if s.queues == nil {
		s.queues = map[string][]func(){}
	}
	q, running := s.queues[chat]
	s.queues[chat] = append(q, run)
	if !running {
		go s.drain(chat)
	}
}

// drain roda a fila até esvaziar, e então ela some.
func (s *Server) drain(chat string) {
	for {
		s.qmu.Lock()
		q := s.queues[chat]
		if len(q) == 0 {
			delete(s.queues, chat)
			s.qmu.Unlock()
			return
		}
		run := q[0]
		s.queues[chat] = q[1:]
		s.qmu.Unlock()
		run()
	}
}

func (s *Server) reply(cc *conn, f Frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.clients[cc]; !ok {
		return
	}
	select {
	case cc.out <- f:
	default:
		s.drop(cc)
	}
}
