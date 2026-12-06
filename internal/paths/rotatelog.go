package paths

import (
	"os"
	"sync"
)

// LogMax: tamanho a partir do qual o daemon.log vira daemon.log.1.
const LogMax = 5 << 20

// RotatingLog é um arquivo de log (0600, só acrescenta) que, ao passar de max
// bytes, vira path+".1" (o que já estava lá se perde) e recomeça vazio. Guarda
// o último trecho sem deixar o log crescer sem limite num daemon que roda por
// semanas.
type RotatingLog struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

// OpenRotatingLog abre o log; se ele já passou de max, gira antes de começar.
func OpenRotatingLog(path string, max int64) (*RotatingLog, error) {
	l := &RotatingLog{path: path, max: max}
	if err := l.open(); err != nil {
		return nil, err
	}
	if l.size > max {
		if err := l.rotate(); err != nil {
			l.f.Close()
			return nil, err
		}
	}
	return l, nil
}

func (l *RotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *RotatingLog) rotate() error {
	l.f.Close()
	if err := os.Rename(l.path, l.path+".1"); err != nil {
		_ = l.open() // não girou: segue escrevendo no mesmo
		return err
	}
	return l.open()
}

func (l *RotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(p)) > l.max {
		// Se girar falhar, segue no arquivo atual: perder o log é pior que crescer.
		_ = l.rotate()
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *RotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
