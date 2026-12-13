package main

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure Go: no C compiler needed on any platform
)

// Store is our own message archive. whatsmeow keeps the encryption session
// in a separate database; this one holds every message we have ever seen so
// reads never depend on the phone being online.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS chats (
	jid      TEXT PRIMARY KEY,   -- canonical JID (phone number form when known)
	wa_jid   TEXT,               -- JID as WhatsApp last addressed it (may be @lid)
	name     TEXT NOT NULL DEFAULT '',
	is_group INTEGER NOT NULL DEFAULT 0,
	last_ts  INTEGER NOT NULL DEFAULT 0,
	unread   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS messages (
	chat        TEXT NOT NULL,
	id          TEXT NOT NULL,
	sender      TEXT NOT NULL DEFAULT '',
	sender_name TEXT NOT NULL DEFAULT '',
	from_me     INTEGER NOT NULL DEFAULT 0,
	ts          INTEGER NOT NULL,
	kind        TEXT NOT NULL DEFAULT 'text',
	text        TEXT NOT NULL DEFAULT '',
	media_mime  TEXT NOT NULL DEFAULT '',
	media_name  TEXT NOT NULL DEFAULT '',
	quoted_id   TEXT NOT NULL DEFAULT '',
	raw         BLOB,
	edited      INTEGER NOT NULL DEFAULT 0,
	deleted     INTEGER NOT NULL DEFAULT 0,
	transcript  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (chat, id)
);
CREATE INDEX IF NOT EXISTS messages_chat_ts ON messages(chat, ts);
CREATE INDEX IF NOT EXISTS messages_ts ON messages(ts);
CREATE INDEX IF NOT EXISTS messages_sender ON messages(sender);
CREATE TABLE IF NOT EXISTS reactions (
	chat   TEXT NOT NULL,
	msg_id TEXT NOT NULL,
	sender TEXT NOT NULL,
	emoji  TEXT NOT NULL,
	ts     INTEGER NOT NULL,
	PRIMARY KEY (chat, msg_id, sender)
);
-- Everything we sent, for rate limiting across restarts.
CREATE TABLE IF NOT EXISTS sends (
	ts        INTEGER NOT NULL,
	chat      TEXT NOT NULL,
	kind      TEXT NOT NULL,
	text_hash TEXT NOT NULL DEFAULT '',
	new_chat  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS sends_ts ON sends(ts);
`

func openStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", sqliteDSN(path, "journal_mode(WAL)", "busy_timeout(10000)", "synchronous(NORMAL)"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("init schema: %w", err)
	}
	return &Store{db: db}, nil
}

type MsgRow struct {
	Chat, ID, Sender, SenderName string
	FromMe                       bool
	TS                           time.Time
	Kind, Text, Mime, FileName   string
	QuotedID                     string
	Raw                          []byte
	Edited, Deleted              bool
	Transcript                   string
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *Store) putMessage(x execer, m MsgRow) error {
	_, err := x.Exec(`INSERT INTO messages (chat,id,sender,sender_name,from_me,ts,kind,text,media_mime,media_name,quoted_id,raw)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(chat,id) DO UPDATE SET
			sender=excluded.sender,
			sender_name=CASE WHEN excluded.sender_name!='' THEN excluded.sender_name ELSE messages.sender_name END,
			kind=excluded.kind,
			text=CASE WHEN messages.edited=1 THEN messages.text ELSE excluded.text END,
			media_mime=excluded.media_mime, media_name=excluded.media_name,
			quoted_id=excluded.quoted_id, raw=excluded.raw`,
		m.Chat, m.ID, m.Sender, m.SenderName, b2i(m.FromMe), m.TS.Unix(), m.Kind, m.Text, m.Mime, m.FileName, m.QuotedID, m.Raw)
	return err
}

func (s *Store) touchChat(x execer, jid, waJID string, isGroup bool, ts time.Time, incrUnread, resetUnread bool) error {
	unread := "unread"
	if resetUnread {
		unread = "0"
	} else if incrUnread {
		unread = "unread+1"
	}
	_, err := x.Exec(`INSERT INTO chats (jid, wa_jid, is_group, last_ts, unread) VALUES (?,?,?,?,?)
		ON CONFLICT(jid) DO UPDATE SET
			wa_jid=CASE WHEN excluded.wa_jid!='' THEN excluded.wa_jid ELSE chats.wa_jid END,
			is_group=excluded.is_group,
			last_ts=MAX(chats.last_ts, excluded.last_ts),
			unread=`+unread,
		jid, waJID, b2i(isGroup), ts.Unix(), b2i(incrUnread))
	return err
}

func (s *Store) setChatName(jid, name string, isGroup bool) {
	if name == "" {
		return
	}
	s.db.Exec(`INSERT INTO chats (jid, name, is_group) VALUES (?,?,?)
		ON CONFLICT(jid) DO UPDATE SET name=excluded.name`, jid, name, b2i(isGroup))
}

func (s *Store) setUnread(jid string, n int) {
	s.db.Exec(`UPDATE chats SET unread=? WHERE jid=?`, n, jid)
}

func (s *Store) markDeleted(x execer, chat, id string) {
	x.Exec(`UPDATE messages SET deleted=1 WHERE chat=? AND id=?`, chat, id)
}

func (s *Store) applyEdit(x execer, chat, id, text string) {
	x.Exec(`UPDATE messages SET text=?, edited=1 WHERE chat=? AND id=?`, text, chat, id)
}

func (s *Store) putReaction(x execer, chat, msgID, sender, emoji string, ts time.Time) {
	if emoji == "" {
		x.Exec(`DELETE FROM reactions WHERE chat=? AND msg_id=? AND sender=?`, chat, msgID, sender)
		return
	}
	x.Exec(`INSERT INTO reactions (chat,msg_id,sender,emoji,ts) VALUES (?,?,?,?,?)
		ON CONFLICT DO UPDATE SET emoji=excluded.emoji, ts=excluded.ts`, chat, msgID, sender, emoji, ts.Unix())
}

const msgCols = `chat,id,sender,sender_name,from_me,ts,kind,text,media_mime,media_name,quoted_id,edited,deleted,transcript`

func scanMsgs(rows *sql.Rows) ([]MsgRow, error) {
	defer rows.Close()
	var out []MsgRow
	for rows.Next() {
		var m MsgRow
		var ts int64
		var fromMe, edited, deleted int
		if err := rows.Scan(&m.Chat, &m.ID, &m.Sender, &m.SenderName, &fromMe, &ts, &m.Kind, &m.Text, &m.Mime, &m.FileName, &m.QuotedID, &edited, &deleted, &m.Transcript); err != nil {
			return nil, err
		}
		m.FromMe, m.Edited, m.Deleted = fromMe == 1, edited == 1, deleted == 1
		m.TS = time.Unix(ts, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) getMessage(chat, id string) (*MsgRow, []byte, error) {
	row := s.db.QueryRow(`SELECT raw FROM messages WHERE chat=? AND id=?`, chat, id)
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil, fmt.Errorf("message %s not found in this chat", id)
		}
		return nil, nil, err
	}
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages WHERE chat=? AND id=?`, chat, id)
	if err != nil {
		return nil, nil, err
	}
	ms, err := scanMsgs(rows)
	if err != nil || len(ms) == 0 {
		return nil, nil, fmt.Errorf("message %s not found", id)
	}
	return &ms[0], raw, nil
}

type MsgQuery struct {
	Chat, Sender, Text string
	Before, After      time.Time
	Limit              int
}

// queryMessages returns the newest matching messages, oldest first.
func (s *Store) queryMessages(q MsgQuery) ([]MsgRow, error) {
	var where []string
	var args []any
	if q.Chat != "" {
		where, args = append(where, "chat=?"), append(args, q.Chat)
	}
	if q.Sender != "" {
		where, args = append(where, "sender=?"), append(args, q.Sender)
	}
	if q.Text != "" {
		for _, w := range strings.Fields(q.Text) {
			where = append(where, "(text LIKE ? ESCAPE '\\' OR media_name LIKE ? ESCAPE '\\' OR transcript LIKE ? ESCAPE '\\')")
			p := "%" + likeEscape(w) + "%"
			args = append(args, p, p, p)
		}
	}
	if !q.Before.IsZero() {
		where, args = append(where, "ts<?"), append(args, q.Before.Unix())
	}
	if !q.After.IsZero() {
		where, args = append(where, "ts>?"), append(args, q.After.Unix())
	}
	sqlq := `SELECT ` + msgCols + ` FROM messages`
	if len(where) > 0 {
		sqlq += " WHERE " + strings.Join(where, " AND ")
	}
	sqlq += " ORDER BY ts DESC LIMIT ?"
	args = append(args, q.Limit)
	rows, err := s.db.Query(sqlq, args...)
	if err != nil {
		return nil, err
	}
	ms, err := scanMsgs(rows)
	for i, j := 0, len(ms)-1; i < j; i, j = i+1, j-1 {
		ms[i], ms[j] = ms[j], ms[i]
	}
	return ms, err
}

func (s *Store) reactionsFor(chat string, ids []string) map[string][]string {
	out := map[string][]string{}
	if len(ids) == 0 {
		return out
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{chat}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT msg_id, emoji, sender FROM reactions WHERE chat=? AND msg_id IN (`+ph+`)`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, emoji, sender string
		rows.Scan(&id, &emoji, &sender)
		out[id] = append(out[id], emoji+"|"+sender)
	}
	return out
}

type ChatRow struct {
	JID, WAJID, Name string
	IsGroup          bool
	LastTS           time.Time
	Unread           int
}

func (s *Store) listChats(limit int) ([]ChatRow, error) {
	rows, err := s.db.Query(`SELECT jid, COALESCE(wa_jid,''), name, is_group, last_ts, unread FROM chats
		WHERE last_ts > 0 ORDER BY last_ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatRow
	for rows.Next() {
		var c ChatRow
		var g int
		var ts int64
		rows.Scan(&c.JID, &c.WAJID, &c.Name, &g, &ts, &c.Unread)
		c.IsGroup, c.LastTS = g == 1, time.Unix(ts, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) getChat(jid string) (ChatRow, bool) {
	var c ChatRow
	var g int
	var ts int64
	err := s.db.QueryRow(`SELECT jid, COALESCE(wa_jid,''), name, is_group, last_ts, unread FROM chats WHERE jid=?`, jid).
		Scan(&c.JID, &c.WAJID, &c.Name, &g, &ts, &c.Unread)
	c.IsGroup, c.LastTS = g == 1, time.Unix(ts, 0)
	return c, err == nil
}

func (s *Store) lastSenderName(jid string) string {
	var n string
	s.db.QueryRow(`SELECT sender_name FROM messages WHERE sender=? AND sender_name!='' ORDER BY ts DESC LIMIT 1`, jid).Scan(&n)
	return n
}

func (s *Store) lastMessage(chat string) *MsgRow {
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages WHERE chat=? ORDER BY ts DESC LIMIT 1`, chat)
	if err != nil {
		return nil
	}
	ms, _ := scanMsgs(rows)
	if len(ms) == 0 {
		return nil
	}
	return &ms[0]
}

func (s *Store) oldestMessage(chat string) *MsgRow {
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages WHERE chat=? ORDER BY ts ASC LIMIT 1`, chat)
	if err != nil {
		return nil
	}
	ms, _ := scanMsgs(rows)
	if len(ms) == 0 {
		return nil
	}
	return &ms[0]
}

func (s *Store) countMessages(chat string) int {
	var n int
	if chat == "" {
		s.db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&n)
	} else {
		s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE chat=?`, chat).Scan(&n)
	}
	return n
}

func (s *Store) setTranscript(chat, id, t string) {
	s.db.Exec(`UPDATE messages SET transcript=? WHERE chat=? AND id=?`, t, chat, id)
}

// mergeJID moves everything filed under an old JID (usually an @lid one we
// couldn't map yet) to its canonical phone-number JID.
func (s *Store) mergeJID(from, to string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`UPDATE OR IGNORE messages SET chat=? WHERE chat=?`,
		`DELETE FROM messages WHERE chat=?2 AND ?1 IS NOT NULL`,
		`UPDATE messages SET sender=? WHERE sender=?`,
		`UPDATE OR IGNORE reactions SET chat=? WHERE chat=?`,
		`UPDATE OR IGNORE reactions SET sender=? WHERE sender=?`,
		`UPDATE sends SET chat=? WHERE chat=?`,
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st, to, from); err != nil {
			return err
		}
	}
	var name string
	var g, unread int
	var ts int64
	if tx.QueryRow(`SELECT name, is_group, last_ts, unread FROM chats WHERE jid=?`, from).Scan(&name, &g, &ts, &unread) == nil {
		tx.Exec(`INSERT INTO chats (jid, wa_jid, name, is_group, last_ts, unread) VALUES (?,?,?,?,?,?)
			ON CONFLICT(jid) DO UPDATE SET last_ts=MAX(chats.last_ts, excluded.last_ts),
			unread=MAX(chats.unread, excluded.unread),
			name=CASE WHEN chats.name='' THEN excluded.name ELSE chats.name END`, to, from, name, g, ts, unread)
		tx.Exec(`DELETE FROM chats WHERE jid=?`, from)
	}
	return tx.Commit()
}

func (s *Store) lidJIDs() []string {
	rows, err := s.db.Query(`SELECT jid FROM chats WHERE jid LIKE '%@lid' UNION SELECT DISTINCT sender FROM messages WHERE sender LIKE '%@lid'`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var j string
		rows.Scan(&j)
		out = append(out, j)
	}
	return out
}

// ---- send log ----

func (s *Store) logSend(chat, kind, hash string, newChat bool) {
	s.db.Exec(`INSERT INTO sends (ts, chat, kind, text_hash, new_chat) VALUES (?,?,?,?,?)`,
		time.Now().Unix(), chat, kind, hash, b2i(newChat))
}

func (s *Store) sendsSince(t time.Time) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sends WHERE ts>=?`, t.Unix()).Scan(&n)
	return n
}

func (s *Store) newChatsSince(t time.Time) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(DISTINCT chat) FROM sends WHERE ts>=? AND new_chat=1`, t.Unix()).Scan(&n)
	return n
}

func (s *Store) sameTextRecipientsSince(hash string, t time.Time, exclude string) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(DISTINCT chat) FROM sends WHERE ts>=? AND text_hash=? AND chat!=?`, t.Unix(), hash, exclude).Scan(&n)
	return n
}

func (s *Store) lastSendTime() time.Time {
	var ts sql.NullInt64
	s.db.QueryRow(`SELECT MAX(ts) FROM sends`).Scan(&ts)
	if !ts.Valid {
		return time.Time{}
	}
	return time.Unix(ts.Int64, 0)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// sqliteDSN builds a modernc.org/sqlite connection string. Pragmas apply to
// every pooled connection, not just the first.
func sqliteDSN(path string, pragmas ...string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows: C:/x -> file:///C:/x
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
