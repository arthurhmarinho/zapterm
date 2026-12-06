// Package paths centraliza onde o zapterm guarda dados e onde fica o socket.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// DataDir devolve ~/.local/share/zapterm (respeitando XDG_DATA_HOME) e cria
// a pasta com permissão 0700: ela guarda a sessão do WhatsApp e as mensagens.
//
// ZAPTERM_DATA_DIR troca a pasta toda (o modo demonstração usa uma temporária).
func DataDir() (string, error) {
	if dir := os.Getenv("ZAPTERM_DATA_DIR"); dir != "" {
		return dir, os.MkdirAll(dir, 0o700)
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(base, "zapterm")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// SessionDB é o banco do whatsmeow (chaves de criptografia, contatos).
func SessionDB() (string, error) { return inData("session.db") }

// MessagesDB é o banco do zapterm (chats e mensagens).
func MessagesDB() (string, error) { return inData("zapterm.db") }

// Lock é o arquivo travado (flock) pelo daemon enquanto roda: impede dois
// daemons no mesmo banco.
func Lock() (string, error) { return inData("daemon.lock") }

// Log é o arquivo de log do daemon.
func Log() (string, error) { return inData("daemon.log") }

// Drafts guarda os rascunhos de uma conta (só o número dela).
func Drafts(user string) (string, error) { return inData("drafts-" + user + ".json") }

// Outbox guarda o que uma conta mandou enviar e ainda não saiu.
func Outbox(user string) (string, error) { return inData("outbox-" + user + ".json") }

func inData(name string) (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// CacheDir devolve ~/.cache/zapterm (respeitando XDG_CACHE_HOME). Tudo
// aqui pode ser apagado: é baixado de novo quando preciso.
//
// ZAPTERM_CACHE_DIR troca a pasta toda (o modo demonstração usa uma temporária).
func CacheDir() (string, error) {
	if dir := os.Getenv("ZAPTERM_CACHE_DIR"); dir != "" {
		return dir, os.MkdirAll(dir, 0o700)
	}
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".cache")
	}
	dir := filepath.Join(base, "zapterm")
	return dir, os.MkdirAll(dir, 0o700)
}

// MediaDir guarda fotos, vídeos e documentos baixados.
func MediaDir() (string, error) { return cacheSub("media") }

// AvatarDir guarda fotos de perfil.
func AvatarDir() (string, error) { return cacheSub("avatars") }

func cacheSub(name string) (string, error) {
	base, err := CacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, name)
	return dir, os.MkdirAll(dir, 0o700)
}

// Socket fica em $XDG_RUNTIME_DIR; no Void sem systemd essa variável pode
// faltar, então cai para /tmp/zapterm-<uid>.sock.
func Socket() string {
	// ZAPTERM_SOCKET troca o socket (o modo demonstração usa um próprio).
	if p := os.Getenv("ZAPTERM_SOCKET"); p != "" {
		return p
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "zapterm.sock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("zapterm-%d.sock", os.Getuid()))
}

// WriteAtomic grava o arquivo inteiro de uma vez (temporário na mesma pasta e
// rename): quem lê vê o conteúdo antigo ou o novo, nunca a metade.
func WriteAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp") // 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	// Sem o Sync, uma queda de energia logo depois do rename pode deixar o
	// arquivo novo vazio: o rename chega ao disco antes dos dados.
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(path)) // o próprio rename também precisa chegar ao disco
}

// Os testes trocam para ver o que é gravado no disco.
var syncFile = func(f *os.File) error { return f.Sync() }

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = syncFile(d)
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}
