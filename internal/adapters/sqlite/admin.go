package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

func encode(v any) string { b, _ := json.Marshal(v); return string(b) }
func timestamp() string   { return time.Now().UTC().Format(time.RFC3339Nano) }

func (r *Repository) Settings(ctx context.Context) (domain.Settings, error) {
	var s domain.Settings
	var payload string
	err := r.db.QueryRowContext(ctx, `SELECT payload FROM settings WHERE id=1`).Scan(&payload)
	if err != nil {
		return s, err
	}
	err = json.Unmarshal([]byte(payload), &s)
	return s, err
}
func (r *Repository) SaveSettings(ctx context.Context, s domain.Settings, actor string) (domain.Settings, error) {
	if err := s.Validate(); err != nil {
		return s, fmt.Errorf("%w: %s", application.ErrInvalid, err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	var old string
	var rev int64
	if err = tx.QueryRowContext(ctx, `SELECT revision,payload FROM settings WHERE id=1`).Scan(&rev, &old); err != nil {
		return s, err
	}
	if s.Revision != rev {
		return s, application.ErrConflict
	}
	s.Revision++
	result, err := tx.ExecContext(ctx, `UPDATE settings SET revision=?,payload=? WHERE id=1 AND revision=?`, s.Revision, encode(s), rev)
	if err != nil {
		return s, err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return s, application.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_log(at,actor,action,target,before_payload,after_payload) VALUES(?,?,'settings.update','settings',?,?)`, timestamp(), actor, old, encode(s)); err != nil {
		return s, err
	}
	return s, tx.Commit()
}

func (r *Repository) queryJSON(ctx context.Context, q string, args ...any) ([]map[string]any, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var item map[string]any
		if err = json.Unmarshal([]byte(raw), &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type collectionSQL struct{ table, fields, id, text, date, state, sender string }

func collection(name string) (collectionSQL, bool) {
	collections := map[string]collectionSQL{
		"events":        {table: "events e", id: "e.key", fields: `'id',e.key,'event',json(e.payload),'legacy',NOT EXISTS(SELECT 1 FROM event_revisions h WHERE h.event_key=e.key)`, text: "json_extract(e.payload,'$.title')", date: "json_extract(e.payload,'$.date')", state: "json_extract(e.payload,'$.status')"},
		"messages":      {table: "messages e", id: "e.id", fields: `'id',e.id,'at',e.at,'group_jid',e.group_jid,'sender',e.sender,'text',e.text,'processed',e.processed`, text: "e.text", date: "e.at", state: "CASE WHEN e.processed=1 THEN 'processed' ELSE 'pending' END", sender: "e.sender"},
		"analyses":      {table: "analysis_runs e", id: "e.id", fields: `'id',e.id,'started_at',e.started_at,'finished_at',e.finished_at,'state',e.state,'error',e.error,'model',e.model,'settings_revision',e.settings_revision,'decision_count',json_array_length(e.decisions)`, text: "e.error", date: "e.started_at", state: "e.state"},
		"notifications": {table: "outbox e LEFT JOIN notification_meta m ON m.id=e.id", id: "e.id", fields: `'id',e.id,'body',e.body,'sent',e.sent,'created_at',m.created_at,'sent_at',m.sent_at,'event_key',m.event_key,'run_id',m.run_id`, text: "e.body", date: "m.created_at", state: "CASE WHEN e.sent=1 THEN 'sent' ELSE 'pending' END"},
		"audit":         {table: "audit_log e", id: "e.id", fields: `'id',e.id,'at',e.at,'actor',e.actor,'action',e.action,'target',e.target,'before',json(e.before_payload),'after',json(e.after_payload)`, text: "e.action", date: "e.at", state: "''"},
	}
	c, ok := collections[name]
	return c, ok
}

func (r *Repository) Search(ctx context.Context, name string, f application.Filter) (application.Page, error) {
	if err := f.Validate(name); err != nil {
		return application.Page{}, err
	}
	c, ok := collection(name)
	if !ok {
		return application.Page{}, application.ErrInvalid
	}
	where := []string{"1=1"}
	args := []any{}
	if f.Cursor > 0 {
		where = append(where, "e.rowid < ?")
		args = append(args, f.Cursor)
	}
	if f.Query != "" {
		where = append(where, "instr(lower("+c.text+"),lower(?))>0")
		args = append(args, f.Query)
	}
	if f.Status != "" {
		where = append(where, c.state+"=?")
		args = append(args, f.Status)
	}
	if f.Sender != "" {
		if c.sender == "" {
			return application.Page{}, application.ErrInvalid
		}
		where = append(where, "instr("+c.sender+",?)>0")
		args = append(args, f.Sender)
	}
	if name == "events" {
		if f.From != "" {
			where = append(where, c.date+">=?")
			args = append(args, f.From)
		}
		if f.To != "" {
			where = append(where, c.date+"<=?")
			args = append(args, f.To)
		}
	} else if f.From != "" || f.To != "" {
		s, err := r.Settings(ctx)
		if err != nil {
			return application.Page{}, err
		}
		if f.From != "" {
			start, _ := time.ParseInLocation("2006-01-02", f.From, s.Location())
			where = append(where, "julianday("+c.date+")>=julianday(?)")
			args = append(args, start.UTC().Format(time.RFC3339))
		}
		if f.To != "" {
			end, _ := time.ParseInLocation("2006-01-02", f.To, s.Location())
			where = append(where, "julianday("+c.date+")<julianday(?)")
			args = append(args, end.AddDate(0, 0, 1).UTC().Format(time.RFC3339))
		}
	}
	args = append(args, f.Limit+1)
	items, err := r.queryJSON(ctx, "SELECT json_object('_cursor',e.rowid,"+c.fields+") FROM "+c.table+" WHERE "+strings.Join(where, " AND ")+" ORDER BY e.rowid DESC LIMIT ?", args...)
	if err != nil {
		return application.Page{}, err
	}
	p := application.Page{Items: items}
	if len(items) > f.Limit {
		p.Items = items[:f.Limit]
		p.NextCursor = strconv.FormatInt(int64(p.Items[len(p.Items)-1]["_cursor"].(float64)), 10)
	}
	for _, v := range p.Items {
		delete(v, "_cursor")
	}
	return p, nil
}

func (r *Repository) Detail(ctx context.Context, name, id string) (map[string]any, error) {
	c, ok := collection(name)
	if !ok {
		return nil, application.ErrInvalid
	}
	items, err := r.queryJSON(ctx, "SELECT json_object("+c.fields+") FROM "+c.table+" WHERE "+c.id+"=?", id)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, application.ErrNotFound
	}
	item := items[0]
	switch name {
	case "events":
		item["history"], err = r.queryJSON(ctx, `SELECT json_object('id',id,'run_id',run_id,'event',json(payload),'created_at',created_at) FROM event_revisions WHERE event_key=? ORDER BY id DESC LIMIT 100`, id)
	case "messages":
		item["analyses"], err = r.queryJSON(ctx, `SELECT json_object('id',id,'state',state,'started_at',started_at) FROM analysis_runs WHERE EXISTS(SELECT 1 FROM json_each(input,'$.new_messages') WHERE json_extract(value,'$.id')=?) OR EXISTS(SELECT 1 FROM json_each(input,'$.previous') WHERE json_extract(value,'$.id')=?) ORDER BY id DESC LIMIT 100`, id, id)
	case "analyses":
		var input, decisions, prompt, version string
		err = r.db.QueryRowContext(ctx, `SELECT input,decisions,prompt,prompt_version FROM analysis_runs WHERE id=?`, id).Scan(&input, &decisions, &prompt, &version)
		if err != nil {
			return nil, err
		}
		var in domain.AnalysisInput
		var d []domain.AnalysisDecision
		if err = json.Unmarshal([]byte(input), &in); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(decisions), &d); err != nil {
			return nil, err
		}
		item["input"] = in
		item["decisions"] = d
		item["prompt"] = prompt
		item["prompt_version"] = version
	case "notifications":
		item["attempts"], err = r.queryJSON(ctx, `SELECT json_object('id',id,'started_at',started_at,'finished_at',finished_at,'state',state,'error',error) FROM delivery_attempts WHERE notification_id=? ORDER BY id DESC LIMIT 100`, id)
	}
	return item, err
}
func (r *Repository) Counts(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	for name, q := range map[string]string{"messages": "SELECT count(*) FROM messages", "pending_messages": "SELECT count(*) FROM messages WHERE processed=0", "events": "SELECT count(*) FROM events", "pending_notifications": "SELECT count(*) FROM outbox WHERE sent=0", "sent_notifications": "SELECT count(*) FROM outbox WHERE sent=1", "analyses": "SELECT count(*) FROM analysis_runs", "failed_analyses": "SELECT count(*) FROM analysis_runs WHERE state IN ('failed','invalid','interrupted')"} {
		var n int
		if err := r.db.QueryRowContext(ctx, q).Scan(&n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, nil
}

func (r *Repository) DeliveryStatus(ctx context.Context) (map[string]any, error) {
	rows, err := r.queryJSON(ctx, `SELECT json_object('state',state,'started_at',started_at,'finished_at',finished_at,'error',error) FROM delivery_attempts ORDER BY id DESC LIMIT 1`)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func (r *Repository) CreateSession(ctx context.Context, hash string, expires time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE expires_at<=?`, timestamp()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO admin_sessions(token_hash,expires_at) VALUES(?,?)`, hash, expires.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}
func (r *Repository) HasSession(ctx context.Context, hash string, now time.Time) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM admin_sessions WHERE token_hash=? AND julianday(expires_at)>julianday(?)`, hash, now.UTC().Format(time.RFC3339Nano)).Scan(&n)
	return n == 1, err
}
func (r *Repository) DeleteSession(ctx context.Context, hash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash=?`, hash)
	return err
}

func (r *Repository) DeleteEvent(ctx context.Context, key, actor string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var payload string
	if err = tx.QueryRowContext(ctx, `SELECT payload FROM events WHERE key=?`, key).Scan(&payload); err == sql.ErrNoRows {
		return application.ErrNotFound
	} else if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM events WHERE key=?`, key); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_log(at,actor,action,target,before_payload) VALUES(?,?,'event.delete',?,?)`, timestamp(), actor, key, payload); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) DeleteAllEvents(ctx context.Context, actor string) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT key,payload FROM events ORDER BY key`)
	if err != nil {
		return 0, err
	}
	type eventRecord struct{ key, payload string }
	events := []eventRecord{}
	for rows.Next() {
		var event eventRecord
		if err = rows.Scan(&event.key, &event.payload); err != nil {
			rows.Close()
			return 0, err
		}
		events = append(events, event)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err = rows.Close(); err != nil {
		return 0, err
	}
	if len(events) == 0 {
		return 0, tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM events`); err != nil {
		return 0, err
	}
	for _, event := range events {
		if _, err = tx.ExecContext(ctx, `INSERT INTO audit_log(at,actor,action,target,before_payload) VALUES(?,?,'event.delete',?,?)`, timestamp(), actor, event.key, event.payload); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return len(events), nil
}

func scanCommand(row interface{ Scan(...any) error }) (application.Command, error) {
	var c application.Command
	var finished sql.NullString
	err := row.Scan(&c.ID, &c.Kind, &c.Target, &c.State, &c.CreatedAt, &finished, &c.Result)
	c.FinishedAt = finished.String
	if err == sql.ErrNoRows {
		err = application.ErrNotFound
	}
	return c, err
}

const commandColumns = `id,kind,target,state,created_at,finished_at,result`

func (r *Repository) Command(ctx context.Context, id int64) (application.Command, error) {
	return scanCommand(r.db.QueryRowContext(ctx, `SELECT `+commandColumns+` FROM admin_commands WHERE id=?`, id))
}
func (r *Repository) CreateCommand(ctx context.Context, kind, target, key string) (application.Command, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return application.Command{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO admin_commands(kind,target,idempotency_key,state,created_at) VALUES(?,?,?,'queued',?)`, kind, target, key, timestamp())
	if err != nil {
		return application.Command{}, err
	}
	c, err := scanCommand(tx.QueryRowContext(ctx, `SELECT `+commandColumns+` FROM admin_commands WHERE idempotency_key=?`, key))
	if err != nil {
		return c, err
	}
	if c.Kind != kind || c.Target != target {
		return c, application.ErrConflict
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO audit_log(at,actor,action,target,after_payload) VALUES(?,'admin','command.create',?,?)`, timestamp(), strconv.FormatInt(c.ID, 10), encode(c)); err != nil {
			return c, err
		}
	}
	return c, tx.Commit()
}
func (r *Repository) NextCommand(ctx context.Context) (*application.Command, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c, err := scanCommand(tx.QueryRowContext(ctx, `SELECT `+commandColumns+` FROM admin_commands WHERE state='queued' ORDER BY id LIMIT 1`))
	if err == application.ErrNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE admin_commands SET state='running' WHERE id=?`, c.ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	c.State = "running"
	return &c, nil
}
func (r *Repository) FinishCommand(ctx context.Context, id int64, state, result string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE admin_commands SET state=?,result=?,finished_at=? WHERE id=?`, state, result, timestamp(), id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_log(at,actor,action,target,after_payload) VALUES(?,'worker','command.finish',?,?)`, timestamp(), strconv.FormatInt(id, 10), encode(map[string]any{"state": state, "result": result})); err != nil {
		return err
	}
	return tx.Commit()
}
