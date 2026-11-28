package sqlite

import (
	"context"
	"database/sql"
	"time"

	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

func (r *Repository) BeginAnalysis(ctx context.Context, run domain.AnalysisRecord) (int64, error) {
	res, err := r.db.ExecContext(ctx, `INSERT INTO analysis_runs(started_at,state,model,prompt,prompt_version,settings_revision,input) VALUES(?,'running',?,?,?,?,?)`, run.StartedAt, run.Model, run.Prompt, run.PromptVersion, run.SettingsRevision, encode(run.Input))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}
func (r *Repository) FailAnalysis(ctx context.Context, id int64, state, reason string, decisions []domain.AnalysisDecision) error {
	_, err := r.db.ExecContext(ctx, `UPDATE analysis_runs SET state=?,error=?,decisions=?,finished_at=? WHERE id=?`, state, reason, encode(decisions), timestamp(), id)
	return err
}
func (r *Repository) CommitTrackedAnalysis(ctx context.Context, id int64, batch []domain.Message, events []domain.Event, notifications []domain.Notification, decisions []domain.AnalysisDecision) error {
	return r.commitAnalysis(ctx, id, batch, events, notifications, decisions)
}
func (r *Repository) BeginDelivery(ctx context.Context, id string) (int64, error) {
	res, err := r.db.ExecContext(ctx, `INSERT INTO delivery_attempts(notification_id,started_at,state) VALUES(?,?,'running')`, id, timestamp())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}
func (r *Repository) FinishDelivery(ctx context.Context, attempt int64, id, state, reason string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE delivery_attempts SET state=?,error=?,finished_at=? WHERE id=?`, state, reason, timestamp(), attempt); err != nil {
		return err
	}
	if state == "sent" {
		if _, err = tx.ExecContext(ctx, `UPDATE outbox SET sent=1 WHERE id=?`, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO notification_meta(id,sent_at) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET sent_at=excluded.sent_at`, id, timestamp()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (r *Repository) PendingNotification(ctx context.Context, id string) (*domain.Notification, error) {
	var n domain.Notification
	err := r.db.QueryRowContext(ctx, `SELECT id,body FROM outbox WHERE id=? AND sent=0`, id).Scan(&n.ID, &n.Body)
	if err == sql.ErrNoRows {
		return nil, application.ErrConflict
	}
	return &n, err
}
func (r *Repository) SummaryExists(ctx context.Context, day string) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox WHERE id=?`, "summary-"+day).Scan(&n)
	return n > 0, err
}
func (r *Repository) MessageCountBetween(ctx context.Context, start, end time.Time) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE julianday(at)>=julianday(?) AND julianday(at)<julianday(?)`, start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano)).Scan(&n)
	return n, err
}
