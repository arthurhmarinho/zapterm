package store

import (
	"database/sql"
	"strings"
	"time"

	"github.com/arthurhmarinho/zapterm/internal/ipc"
)

// Mudanças em mensagens que já estão no banco: edição, remoção e as que
// chegaram antes da mensagem que mudam.

// EditMessage troca o conteúdo da mensagem e o protobuf dela (raw nil mantém o
// que havia) e, se ela for a última do chat, a prévia. Vale a edição mais nova:
// uma mais velha que a já aplicada não muda nada, e nada muda numa mensagem
// apagada, que ainda não chegou ou que é do próprio zapterm. ts em unix ms.
func (s *Store) EditMessage(chat, id, kind, text string, raw []byte, ts int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE messages SET kind = ?, text = ?, edited = 1, edit_ts = ?, raw = COALESCE(?, raw)
		WHERE chat = ? AND id = ? AND edit_ts <= ? AND kind NOT IN ('revoked', 'system', 'waiting')`,
		kind, text, ts, nullBytes(raw), chat, id, ts)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if err := updatePreview(tx, chat, id, text); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// SetRaw troca só o protobuf (e o texto que sai dele), sem marcar como editada:
// a enquete que ganhou uma opção.
func (s *Store) SetRaw(chat, id string, raw []byte) (bool, error) {
	res, err := s.db.Exec(`UPDATE messages SET raw = ? WHERE chat = ? AND id = ?
		AND kind NOT IN ('revoked', 'system', 'waiting')`, raw, chat, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RevokeMessage apaga o conteúdo da mensagem: fica a linha "apagada", sem
// protobuf, citação, reações nem transcrição. É definitivo. Devolve false se
// a mensagem não existe ou já estava apagada.
func (s *Store) RevokeMessage(chat, id string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE messages SET kind = 'revoked', text = '', edited = 0, raw = NULL,
		quote_id = '', quote_sender = '', quote_text = ''
		WHERE chat = ? AND id = ? AND kind NOT IN ('revoked', 'system')`, chat, id)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	for _, q := range []string{
		`DELETE FROM reactions WHERE chat = ? AND msg_id = ?`,
		`DELETE FROM transcripts WHERE chat = ? AND id = ?`,
	} {
		if _, err := tx.Exec(q, chat, id); err != nil {
			return false, err
		}
	}
	if err := updatePreview(tx, chat, id, ""); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// updatePreview põe text na prévia da conversa, se a mensagem for a última.
func updatePreview(tx *sql.Tx, chat, id, text string) error {
	m := ipc.Message{Chat: chat, Text: text}
	var isGroup bool
	err := tx.QueryRow(`SELECT m.sender_name, m.from_me, m.ts, c.is_group FROM messages m
		JOIN chats c ON c.jid = m.chat WHERE m.chat = ? AND m.id = ?`, chat, id).
		Scan(&m.SenderName, &m.FromMe, &m.TS, &isGroup)
	if err != nil {
		return nil // sem conversa (status): não há prévia
	}
	_, err = tx.Exec(`UPDATE chats SET last_text = ? WHERE jid = ? AND last_ts = ?`, preview(m, isGroup), chat, m.TS)
	return err
}

func nullBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// MediaInUse diz se outra mensagem não apagada usa os mesmos arquivos de mídia
// que id. Os arquivos são por ID, e same decide se dois IDs dão no mesmo arquivo
// (o "_" do LIKE casa com qualquer caractere; a palavra final é de same).
func (s *Store) MediaInUse(chat, id, fileID string, same func(string) bool) (bool, error) {
	q := `SELECT id FROM messages WHERE kind != 'revoked' AND NOT (chat = ? AND id = ?) AND id = ?`
	if strings.Contains(fileID, "_") {
		q = `SELECT id FROM messages WHERE kind != 'revoked' AND NOT (chat = ? AND id = ?) AND id LIKE ?`
	}
	rows, err := s.db.Query(q, chat, id, fileID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			return false, err
		}
		if same(other) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ---------- mudanças que chegaram antes da mensagem ----------

const (
	pendingChangeTTL  = 7 * 24 * time.Hour
	pendingChangeMax  = 500       // no banco todo
	pendingPerTarget  = 16        // por mensagem
	pendingChangeSize = 256 << 10 // bytes de uma mudança
)

// PendingChange é uma edição ou remoção recebida cuja mensagem ainda não está
// aqui (ou que espera saber quem é admin). Guarda o acontecimento como veio:
// quem pode mudar o quê é decidido na hora de aplicar.
type PendingChange struct {
	Chat, Target      string
	Event             string // ID da mensagem que traz a mudança
	RawChat           string // a conversa como veio, sem trocar LID por número
	Sender, SenderAlt string
	FromMe            bool
	TS                int64 // unix ms
	Msg               []byte
}

// AddPendingChange guarda a mudança, dentro dos limites: a mais velha sai.
func (s *Store) AddPendingChange(p PendingChange) error {
	if len(p.Msg) > pendingChangeSize {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO pending_changes
		(chat, target, event, raw_chat, sender, sender_alt, from_me, ts, added, msg) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Chat, p.Target, p.Event, p.RawChat, p.Sender, p.SenderAlt, p.FromMe, p.TS, now, p.Msg); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM pending_changes WHERE added < ?`, now-pendingChangeTTL.Milliseconds()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM pending_changes WHERE chat = ? AND target = ? AND rowid NOT IN (
		SELECT rowid FROM pending_changes WHERE chat = ? AND target = ? ORDER BY rowid DESC LIMIT ?)`,
		p.Chat, p.Target, p.Chat, p.Target, pendingPerTarget); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM pending_changes WHERE rowid NOT IN (
		SELECT rowid FROM pending_changes ORDER BY rowid DESC LIMIT ?)`, pendingChangeMax); err != nil {
		return err
	}
	return tx.Commit()
}

const pendingCols = `chat, target, event, raw_chat, sender, sender_alt, from_me, ts, msg`

func scanPending(rows *sql.Rows) ([]PendingChange, error) {
	defer rows.Close()
	var out []PendingChange
	for rows.Next() {
		var p PendingChange
		if err := rows.Scan(&p.Chat, &p.Target, &p.Event, &p.RawChat, &p.Sender, &p.SenderAlt, &p.FromMe, &p.TS, &p.Msg); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TakePendingChanges tira da tabela as mudanças à espera da mensagem e as
// devolve na ordem em que aconteceram.
func (s *Store) TakePendingChanges(chat, target string) ([]PendingChange, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT `+pendingCols+` FROM pending_changes
		WHERE chat = ? AND target = ? AND added >= ? ORDER BY ts, rowid`,
		chat, target, time.Now().Add(-pendingChangeTTL).UnixMilli())
	if err != nil {
		return nil, err
	}
	out, err := scanPending(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(`DELETE FROM pending_changes WHERE chat = ? AND target = ?`, chat, target); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// PendingTargets lista as mensagens que já chegaram e têm mudança à espera (a
// consulta de quem é admin não terminou antes de o daemon sair).
func (s *Store) PendingTargets() ([][2]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT p.chat, p.target FROM pending_changes p
		JOIN messages m ON m.chat = p.chat AND m.id = p.target AND m.kind != 'waiting'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var k [2]string
		if err := rows.Scan(&k[0], &k[1]); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// DropPendingChange tira uma mudança resolvida.
func (s *Store) DropPendingChange(p PendingChange) error {
	_, err := s.db.Exec(`DELETE FROM pending_changes WHERE chat = ? AND target = ? AND event = ? AND sender = ?`,
		p.Chat, p.Target, p.Event, p.Sender)
	return err
}
