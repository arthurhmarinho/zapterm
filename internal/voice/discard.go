package voice

// Discard é um meowcaller.AudioSink que joga o áudio fora. É o sink enquanto a
// chamada toca: sem sink nenhum, a biblioteca guarda até 2 s do que chega e
// entrega 33 quadros de uma vez ao atender. Com ele, a reprodução já está em
// andamento quando o alto-falante entra no lugar.
type Discard struct{}

// WriteFrame não faz nada.
func (Discard) WriteFrame([]float32) error { return nil }

// Close não faz nada.
func (Discard) Close() error { return nil }
