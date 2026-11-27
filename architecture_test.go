package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

func TestMonitorDeduplicatesEventsByTitleAndDate(t *testing.T) {
	base := domain.Event{Key: "meeting", Title: "Reunião", Date: "2026-11-28", Status: "confirmed"}
	for _, tc := range []struct {
		name      string
		change    func(*domain.Event)
		wantCount int
	}{
		{"different key", func(e *domain.Event) { e.Key = "another-meeting" }, 1},
		{"different source", func(e *domain.Event) { e.Source = "Outro comunicado" }, 1},
		{"different action", func(e *domain.Event) { e.Action = "Confirmar presença" }, 1},
		{"different status", func(e *domain.Event) { e.Status = "cancelled" }, 1},
		{"different urgency", func(e *domain.Event) { e.Urgent = true }, 1},
		{"different title", func(e *domain.Event) { e.Key = "party"; e.Title = "Festa" }, 2},
		{"different day", func(e *domain.Event) { e.Key = "next-day"; e.Date = "2026-11-29" }, 2},
		{"different month", func(e *domain.Event) { e.Key = "next-month"; e.Date = "2026-12-28"; e.Urgent = true }, 2},
		{"different year", func(e *domain.Event) { e.Key = "next-year"; e.Date = "2027-11-28"; e.Urgent = true }, 2},
	} {
		for _, sameBatch := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/same_batch=%v", tc.name, sameBatch), func(t *testing.T) {
				ctx := context.Background()
				path := filepath.Join(t.TempDir(), "monitor.db")
				repo, err := sqlite.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { repo.Close() })
				now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
				sender := &recordingNotifier{}
				repeated := base
				tc.change(&repeated)
				run := func(id string, events ...domain.Event) {
					t.Helper()
					if err := repo.SaveMessage(ctx, domain.Message{ID: id, At: now.Format(time.RFC3339), Text: "Comunicado escolar"}); err != nil {
						t.Fatal(err)
					}
					monitor := application.New(repo, fixedAnalyzer{events: events}, sender, time.UTC, "School")
					if err := monitor.Cycle(ctx, now); err != nil {
						t.Fatal(err)
					}
				}
				if sameBatch {
					run("first", base, repeated)
				} else {
					run("first", base)
					if err := repo.Close(); err != nil {
						t.Fatal(err)
					}
					repo, err = sqlite.Open(path)
					if err != nil {
						t.Fatal(err)
					}
					run("repeated", repeated)
				}
				known, err := repo.Known(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if len(known) != tc.wantCount || len(sender.bodies) != tc.wantCount {
					t.Fatalf("wanted %d events and deliveries, got %d events and %d deliveries", tc.wantCount, len(known), len(sender.bodies))
				}
				if tc.wantCount == 1 && known[0] != base {
					t.Fatalf("duplicate overwrote stored event: %+v", known[0])
				}
				pending, err := repo.Pending(ctx)
				if err != nil || len(pending) != 0 {
					t.Fatalf("messages left pending: %v, %v", pending, err)
				}
			})
		}
	}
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
