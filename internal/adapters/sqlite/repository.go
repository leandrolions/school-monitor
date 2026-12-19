package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"school-monitor/internal/domain"
)

type Repository struct {
	db       *sql.DB
	migrated bool
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }
func Open(path string) (*Repository, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS messages(id TEXT PRIMARY KEY, at TEXT, sender TEXT, text TEXT, processed INTEGER DEFAULT 0); CREATE TABLE IF NOT EXISTS events(key TEXT PRIMARY KEY,payload TEXT); CREATE TABLE IF NOT EXISTS outbox(id TEXT PRIMARY KEY,body TEXT,sent INTEGER DEFAULT 0); CREATE TABLE IF NOT EXISTS state(key TEXT PRIMARY KEY,value TEXT);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	r := New(db)
	if err = r.Migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return r, nil
}
func (r *Repository) Close() error { return r.db.Close() }
func (r *Repository) SaveMessage(ctx context.Context, m domain.Message) error {
	_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO messages(id,at,sender,text,group_jid)
 SELECT ?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM messages WHERE id=? AND group_jid=?)`, m.ID, m.At, m.Sender, m.Text, m.GroupJID, strings.TrimPrefix(m.ID, m.GroupJID+"/"), m.GroupJID)
	return err
}
func (r *Repository) messages(ctx context.Context, query string, args ...any) ([]domain.Message, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Message{}
	for rows.Next() {
		var m domain.Message
		if err = rows.Scan(&m.ID, &m.At, &m.Sender, &m.Text, &m.GroupJID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (r *Repository) Pending(ctx context.Context) ([]domain.Message, error) {
	if !r.migrated {
		return r.messages(ctx, "SELECT id,at,sender,text,'' FROM messages WHERE processed=0 ORDER BY at LIMIT 30")
	}
	return r.messages(ctx, `SELECT id,at,sender,text,group_jid FROM messages WHERE processed=0 AND group_jid=(SELECT group_jid FROM messages WHERE processed=0 ORDER BY at,id LIMIT 1) ORDER BY at,id LIMIT 30`)
}
func (r *Repository) Previous(ctx context.Context) ([]domain.Message, error) {
	return r.PreviousForGroup(ctx, "")
}
func (r *Repository) PreviousForGroup(ctx context.Context, group string) ([]domain.Message, error) {
	if !r.migrated {
		return r.messages(ctx, "SELECT id,at,sender,text,'' FROM (SELECT * FROM messages WHERE processed=1 ORDER BY at DESC LIMIT 40) ORDER BY at")
	}
	return r.messages(ctx, `SELECT id,at,sender,text,group_jid FROM (SELECT * FROM messages WHERE processed=1 AND group_jid=? ORDER BY at DESC,id DESC LIMIT 40) ORDER BY at,id`, group)
}

func (r *Repository) Known(ctx context.Context) ([]domain.Event, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT payload FROM events ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Event{}
	for rows.Next() {
		var payload string
		if err = rows.Scan(&payload); err != nil {
			return nil, err
		}
		var ev domain.Event
		if err = json.Unmarshal([]byte(payload), &ev); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
func (r *Repository) CommitAnalysis(ctx context.Context, batch []domain.Message, events []domain.Event, notifications []domain.Notification) error {
	return r.commitAnalysis(ctx, 0, batch, events, notifications, nil)
}
func (r *Repository) commitAnalysis(ctx context.Context, runID int64, batch []domain.Message, events []domain.Event, notifications []domain.Notification, decisions []domain.AnalysisDecision) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, ev := range events {
		payload, _ := json.Marshal(ev)
		if _, err = tx.ExecContext(ctx, "INSERT INTO events(key,payload,first_seen) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET payload=excluded.payload", ev.Key, string(payload), timestamp()); err != nil {
			return err
		}
		if runID > 0 {
			if _, err = tx.ExecContext(ctx, `INSERT INTO event_revisions(event_key,run_id,payload,created_at) VALUES(?,?,?,?)`, ev.Key, runID, string(payload), timestamp()); err != nil {
				return err
			}
		}
	}
	for _, n := range notifications {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO outbox(id,body) VALUES(?,?)", n.ID, n.Body); err != nil {
			return err
		}
		if r.migrated {
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_meta(id,event_key,run_id,created_at) VALUES(?,?,NULLIF(?,0),?)`, n.ID, n.EventKey, runID, timestamp()); err != nil {
				return err
			}
		}
	}
	for _, m := range batch {
		if _, err = tx.ExecContext(ctx, "UPDATE messages SET processed=1 WHERE id=?", m.ID); err != nil {
			return err
		}
	}
	if runID > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE analysis_runs SET state='completed',decisions=?,finished_at=? WHERE id=?`, encode(decisions), timestamp(), runID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (r *Repository) Enqueue(ctx context.Context, n domain.Notification) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO outbox(id,body) VALUES(?,?)", n.ID, n.Body); err != nil {
		return err
	}
	if r.migrated {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_meta(id,created_at) VALUES(?,?)`, n.ID, timestamp()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (r *Repository) NextNotification(ctx context.Context) (*domain.Notification, error) {
	var n domain.Notification
	err := r.db.QueryRowContext(ctx, "SELECT id,body FROM outbox WHERE sent=0 ORDER BY rowid LIMIT 1").Scan(&n.ID, &n.Body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &n, err
}
func (r *Repository) MarkSent(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, "UPDATE outbox SET sent=1 WHERE id=?", id)
	return err
}
func (r *Repository) SummaryDay(ctx context.Context) (string, error) {
	var day string
	err := r.db.QueryRowContext(ctx, "SELECT value FROM state WHERE key='summary'").Scan(&day)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return day, err
}
func (r *Repository) MessageCount(ctx context.Context, day string) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE substr(at,1,10)=?", day).Scan(&n)
	return n, err
}
func (r *Repository) PruneExpiredEvents(ctx context.Context, now time.Time) error {
	_, err := r.db.ExecContext(ctx, expiredEventsDelete, now.Format(time.DateOnly), now.Add(-48*time.Hour).UTC().Format(time.RFC3339Nano))
	return err
}

const expiredEventsDelete = `DELETE FROM events
	WHERE json_valid(payload)
	AND ((json_type(payload, '$.date') = 'text'
	AND length(json_extract(payload, '$.date')) = 10
	AND json_extract(payload, '$.date') GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
	AND json_extract(payload, '$.date') < ?) OR (coalesce(json_extract(payload,'$.date'),'')='' AND julianday(first_seen)<=julianday(?)))`

func (r *Repository) CommitSummary(ctx context.Context, day string, n domain.Notification) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO outbox(id,body) VALUES(?,?)", n.ID, n.Body); err != nil {
		return err
	}
	if r.migrated {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_meta(id,created_at) VALUES(?,?)`, n.ID, timestamp()); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO state(key,value) VALUES('summary',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", day); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) HermesKey(ctx context.Context) (string, error) {
	var key string
	err := r.db.QueryRowContext(ctx, "SELECT value FROM state WHERE key='hermes_api_key'").Scan(&key)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return key, err
}
func (r *Repository) SaveHermesKey(ctx context.Context, key string) error {
	_, err := r.db.ExecContext(ctx, "INSERT INTO state(key,value) VALUES('hermes_api_key',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key)
	return err
}

func (r *Repository) SaveGroupName(ctx context.Context, jid, name string) error {
	if strings.TrimSpace(name) == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, "whatsapp_group:"+jid, name)
	return err
}

func (r *Repository) GroupLabel(ctx context.Context, jid string) (string, error) {
	if jid == "" {
		return "Origem desconhecida", nil
	}
	var name string
	err := r.db.QueryRowContext(ctx, "SELECT value FROM state WHERE key=?", "whatsapp_group:"+jid).Scan(&name)
	if err == sql.ErrNoRows {
		return jid, nil
	}
	return name, err
}
