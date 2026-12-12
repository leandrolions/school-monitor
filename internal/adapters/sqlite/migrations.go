package sqlite

import (
	"context"
	"fmt"
	"school-monitor/internal/domain"
)

const schema = `
CREATE TABLE IF NOT EXISTS schema_version(version INTEGER PRIMARY KEY);
CREATE TABLE IF NOT EXISTS settings(id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, payload TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS analysis_runs(id INTEGER PRIMARY KEY,started_at TEXT NOT NULL,finished_at TEXT,state TEXT NOT NULL,error TEXT NOT NULL DEFAULT '',model TEXT NOT NULL,prompt TEXT NOT NULL,prompt_version TEXT NOT NULL,settings_revision INTEGER NOT NULL,input TEXT NOT NULL,decisions TEXT NOT NULL DEFAULT '[]');
CREATE TABLE IF NOT EXISTS event_revisions(id INTEGER PRIMARY KEY,event_key TEXT NOT NULL,run_id INTEGER NOT NULL,payload TEXT NOT NULL,created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS event_revision_key ON event_revisions(event_key,id);
CREATE INDEX IF NOT EXISTS analysis_run_state ON analysis_runs(state,id);
CREATE TABLE IF NOT EXISTS notification_meta(id TEXT PRIMARY KEY,event_key TEXT,run_id INTEGER,created_at TEXT,sent_at TEXT);
CREATE TABLE IF NOT EXISTS delivery_attempts(id INTEGER PRIMARY KEY,notification_id TEXT NOT NULL,started_at TEXT NOT NULL,finished_at TEXT,state TEXT NOT NULL,error TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS notification_attempt ON delivery_attempts(notification_id,id);
CREATE TABLE IF NOT EXISTS admin_sessions(token_hash TEXT PRIMARY KEY,expires_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS session_expiry ON admin_sessions(expires_at);
CREATE TABLE IF NOT EXISTS admin_commands(id INTEGER PRIMARY KEY,kind TEXT NOT NULL,target TEXT NOT NULL,idempotency_key TEXT NOT NULL UNIQUE,state TEXT NOT NULL,created_at TEXT NOT NULL,finished_at TEXT,result TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS command_state ON admin_commands(state,id);
CREATE TABLE IF NOT EXISTS audit_log(id INTEGER PRIMARY KEY,at TEXT NOT NULL,actor TEXT NOT NULL,action TEXT NOT NULL,target TEXT NOT NULL,before_payload TEXT,after_payload TEXT);
CREATE INDEX IF NOT EXISTS messages_processing ON messages(processed,at);
CREATE INDEX IF NOT EXISTS outbox_delivery ON outbox(sent);
`

func (r *Repository) Migrate(ctx context.Context) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version(version INTEGER PRIMARY KEY)`); err != nil {
		return err
	}
	var version int
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(max(version),0) FROM schema_version`).Scan(&version); err != nil {
		return err
	}
	if version > 4 {
		return fmt.Errorf("unsupported database schema version %d", version)
	}
	if version < 1 {
		if _, err = tx.ExecContext(ctx, schema); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO schema_version(version) VALUES(1)`); err != nil {
			return err
		}
	}
	if version < 2 {
		if _, err = tx.ExecContext(ctx, `ALTER TABLE events ADD COLUMN first_seen TEXT;
			UPDATE events SET first_seen=coalesce((SELECT min(created_at) FROM event_revisions WHERE event_key=events.key),strftime('%Y-%m-%dT%H:%M:%fZ','now'));
			CREATE TRIGGER expire_event_alerts AFTER DELETE ON events BEGIN
				DELETE FROM outbox WHERE sent=0 AND id IN (SELECT id FROM notification_meta WHERE event_key=old.key);
			END;
			INSERT INTO schema_version(version) VALUES(2)`); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err = tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN group_jid TEXT NOT NULL DEFAULT '';
 CREATE INDEX messages_group_processing ON messages(group_jid,processed,at);
 INSERT INTO schema_version(version) VALUES(3)`); err != nil {
			return err
		}
	}
	// Version 3 could assign the current deployment's JID to older records.
	// Only scoped IDs were generated from a WhatsApp message with a known group.
	if version < 4 {
		if _, err = tx.ExecContext(ctx, `UPDATE messages SET group_jid='' WHERE group_jid<>'' AND instr(id,group_jid||'/')<>1;
			UPDATE events SET payload=json_remove(payload,'$.group_jid')
			WHERE json_valid(payload) AND json_extract(payload,'$.group_jid')<>''
			AND instr(key,json_extract(payload,'$.group_jid')||'/')<>1;
			INSERT INTO schema_version(version) VALUES(4)`); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE analysis_runs SET state='interrupted',finished_at=strftime('%Y-%m-%dT%H:%M:%SZ','now'),error='Process stopped before analysis completed' WHERE state='running'; UPDATE delivery_attempts SET state='unknown',finished_at=strftime('%Y-%m-%dT%H:%M:%SZ','now'),error='Delivery confirmation was interrupted' WHERE state='running'; UPDATE admin_commands SET state='failed',finished_at=strftime('%Y-%m-%dT%H:%M:%SZ','now'),result='Process stopped during command execution' WHERE state='running'`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	r.migrated = true
	return nil
}

func (r *Repository) SeedSettings(ctx context.Context, s domain.Settings) error {
	var exists int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM settings WHERE id=1`).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}
	if err := s.Validate(); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO settings(id,revision,payload) VALUES(1,1,?)`, encode(s))
	return err
}
