package main

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"school-monitor/internal/adapters/sqlite"
	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

type fixedAnalyzer struct{ events []domain.Event }

func (a fixedAnalyzer) Extract(context.Context, domain.AnalysisInput) (domain.Analysis, error) {
	return domain.Analysis{Events: a.events}, nil
}

type recordingNotifier struct {
	fail   bool
	bodies []string
}

func (n *recordingNotifier) Send(_ context.Context, body string) error {
	if n.fail {
		return errors.New("delivery unavailable")
	}
	n.bodies = append(n.bodies, body)
	return nil
}
func TestMonitorRetriesDeliveryWithoutDuplicatingAnalysis(t *testing.T) {
	ctx := context.Background()
	repo, err := sqlite.Open(filepath.Join(t.TempDir(), "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	event := domain.Event{Key: "meeting", Title: "Reunião", Date: "2026-11-28", Status: "confirmed"}
	sender := &recordingNotifier{fail: true}
	monitor := application.New(repo, fixedAnalyzer{events: []domain.Event{event}}, sender, time.UTC, "School")
	save := func(id string) {
		t.Helper()
		if err := repo.SaveMessage(ctx, domain.Message{ID: id, At: now.Format(time.RFC3339), Text: "Reunião amanhã"}); err != nil {
			t.Fatal(err)
		}
	}
	save("first")
	if err := monitor.Cycle(ctx, now); err == nil {
		t.Fatal("expected delivery failure")
	}
	pending, err := repo.Pending(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("analysis was not committed: %v, %v", pending, err)
	}
	queued, err := repo.NextNotification(ctx)
	if err != nil || queued == nil {
		t.Fatalf("notification lost: %v", err)
	}
	sender.fail = false
	save("duplicate")
	if err := monitor.Cycle(ctx, now); err != nil {
		t.Fatal(err)
	}
	if len(sender.bodies) != 1 {
		t.Fatalf("expected one delivery, got %d", len(sender.bodies))
	}
	queued, err = repo.NextNotification(ctx)
	if err != nil || queued != nil {
		t.Fatalf("queue not drained: %v, %v", queued, err)
	}
}
func TestAnalysisTransactionRollsBackWhenOutboxFails(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "monitor.db")
	repo, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE TRIGGER reject_notification BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT, 'outbox unavailable'); END")
	if err != nil {
		t.Fatal(err)
	}
	message := domain.Message{ID: "pending", At: "2026-11-27T12:00:00Z", Text: "Reunião amanhã"}
	if err = repo.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	monitor := application.New(repo, fixedAnalyzer{events: []domain.Event{{Key: "meeting", Title: "Reunião", Date: "2026-11-28", Status: "confirmed"}}}, nil, time.UTC, "School")
	if err = monitor.Analyze(ctx, time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("expected outbox failure")
	}
	known, err := repo.Known(ctx)
	if err != nil || len(known) != 0 {
		t.Fatalf("event escaped rollback: %v, %v", known, err)
	}
	pending, err := repo.Pending(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending message lost: %v, %v", pending, err)
	}
}
