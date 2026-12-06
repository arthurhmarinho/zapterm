// Package outbox guarda em disco o que foi mandado enviar e ainda não se sabe
// se saiu: um arquivo 0600 por conta, ao lado dos rascunhos. Cada mudança lê e
// regrava o arquivo debaixo de uma trava, para duas TUIs (e o daemon) não
// apagarem uma a da outra. Só o que se escreveu e os caminhos dos arquivos
// ficam aqui, nunca o conteúdo deles.
package outbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
	"github.com/arthurhmarinho/zapterm/internal/paths"
)

// State é em que pé está o item.
type State string

const (
	Sending State = "enviando" // na fila ou a caminho
	Failed  State = "falhou"   // não saiu; Err diz por quê
	Unknown State = "duvida"   // não se sabe se saiu (a conexão caiu, demorou demais)
)

// Item é um envio. ID é o ID da mensagem no WhatsApp, o mesmo em toda nova
// tentativa.
type Item struct {
	ID    string      `json:"id"`
	Req   ipc.Request `json:"req"`
	State State       `json:"state"`
	Err   string      `json:"err,omitempty"`
	TS    int64       `json:"ts"` // unix ms
	Owner string      `json:"owner,omitempty"`

	// O que a conversa mostra enquanto não sai.
	Kind     string     `json:"kind"`
	Label    string     `json:"label"`
	Quote    *ipc.Quote `json:"quote,omitempty"`
	ChatName string     `json:"chat_name,omitempty"`

	// Para voltar ao campo de escrita como estava.
	Text      string            `json:"text,omitempty"`
	Mentioned map[string]string `json:"mentioned,omitempty"`
	ReplyTo   *ipc.Message      `json:"reply_to,omitempty"`

	Sent []string `json:"sent,omitempty"` // itens do álbum já confirmados
	Temp []string `json:"temp,omitempty"` // arquivos a apagar no fim (colado, gravação)
}

// Load lê os itens da conta.
func Load(user string) ([]Item, error) {
	f, err := paths.Outbox(user)
	if err != nil {
		return nil, err
	}
	return read(f)
}

func read(f string) ([]Item, error) {
	b, err := os.ReadFile(f)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var items []Item
	if err := json.Unmarshal(b, &items); err != nil {
		return nil, fmt.Errorf("%w: %v", errCorrupt, err)
	}
	return items, nil
}

var errCorrupt = errors.New("outbox ilegível")

// Put grava o item (por cima do de mesmo ID).
func Put(user string, it Item) error {
	return update(user, func(items []Item) []Item {
		if i := slices.IndexFunc(items, func(x Item) bool { return x.ID == it.ID }); i >= 0 {
			items[i] = it
			return items
		}
		return append(items, it)
	})
}

// Update muda o item, se ele ainda estiver lá (outra TUI pode ter descartado).
func Update(user string, it Item) error {
	return update(user, func(items []Item) []Item {
		if i := slices.IndexFunc(items, func(x Item) bool { return x.ID == it.ID }); i >= 0 {
			items[i] = it
		}
		return items
	})
}

// Remove tira os itens.
func Remove(user string, ids ...string) error {
	return update(user, func(items []Item) []Item {
		return slices.DeleteFunc(items, func(x Item) bool { return slices.Contains(ids, x.ID) })
	})
}

// Forget apaga o outbox da conta (desconectou).
func Forget(user string) error {
	f, err := paths.Outbox(user)
	if err != nil {
		return err
	}
	if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return locked(f, func() error {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}

func update(user string, fn func([]Item) []Item) error {
	if user == "" {
		return errors.New("a conta ainda não é conhecida")
	}
	f, err := paths.Outbox(user)
	if err != nil {
		return err
	}
	return locked(f, func() error {
		items, err := read(f)
		if errors.Is(err, errCorrupt) {
			// Não dá para ler: fica guardado à parte e não impede de escrever.
			_ = os.Rename(f, fmt.Sprintf("%s.ilegivel-%d", f, time.Now().Unix()))
			err = nil
		}
		if err != nil {
			return err
		}
		had := len(items) > 0
		items = fn(items)
		if len(items) == 0 {
			if !had {
				return nil
			}
			return os.Remove(f)
		}
		b, err := json.Marshal(items)
		if err != nil {
			return err
		}
		return paths.WriteAtomic(f, b) // 0600
	})
}

// locked roda fn com a trava do arquivo (vale entre processos).
func locked(f string, fn func() error) error {
	l, err := os.OpenFile(f+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer l.Close() // solta a trava
	if err := unix.Flock(int(l.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

// Self identifica este processo como dono dos itens que criou.
func Self() string { return ownerOf(os.Getpid()) }

// Alive diz se o dono do item ainda está rodando (e cuida dele).
func Alive(owner string) bool {
	pid, _, ok := strings.Cut(owner, ":")
	n, err := strconv.Atoi(pid)
	return ok && err == nil && n > 0 && ownerOf(n) == owner
}

// ownerOf: PID e quando o processo começou (o PID se repete).
func ownerOf(pid int) string {
	start := ""
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		// Depois do nome (entre parênteses); o começo é o 22º campo.
		if _, rest, ok := strings.Cut(string(b), ") "); ok {
			if f := strings.Fields(rest); len(f) > 19 {
				start = f[19]
			}
		}
	}
	if start == "" {
		return ""
	}
	return fmt.Sprintf("%d:%s", pid, start)
}

// TempInUse reúne os arquivos temporários (colados, gravações) que os envios
// pendentes de todas as contas ainda vão usar: a limpeza do cache não pode
// apagá-los. Se algum outbox não puder ser lido, devolve erro: sem saber o que
// está em uso, não se apaga nada.
func TempInUse() (map[string]bool, error) {
	dir, err := paths.DataDir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "outbox-*.json"))
	if err != nil {
		return nil, err
	}
	use := map[string]bool{}
	for _, f := range files {
		items, err := read(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		for _, it := range items {
			for _, p := range it.Temp {
				use[filepath.Clean(p)] = true
			}
		}
	}
	return use, nil
}
