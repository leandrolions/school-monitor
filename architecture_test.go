package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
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
		{"renamed commitment", func(e *domain.Event) { e.Title = "Encontro de responsáveis" }, 1},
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
				wantDeliveries := tc.wantCount
				wantEvent := base
				updated := tc.wantCount == 1 && (base.Action != repeated.Action || base.Status != repeated.Status || base.Urgent != repeated.Urgent || base.Title != repeated.Title)
				if updated {
					wantEvent = repeated
					if !sameBatch {
						wantDeliveries++
					}
				}
				if len(known) != tc.wantCount || len(sender.bodies) != wantDeliveries {
					t.Fatalf("wanted %d events and deliveries, got %d events and %d deliveries", tc.wantCount, len(known), len(sender.bodies))
				}
				if updated && !sameBatch && !strings.Contains(sender.bodies[1], "Atualização") {
					t.Fatal(sender.bodies)
				}
				if tc.wantCount == 1 && known[0] != wantEvent {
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

func TestEventExpirationBoundaries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "monitor.db")
	repo, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	loc := time.FixedZone("school", -3*3600)
	now := time.Date(2026, 11, 27, 0, 0, 0, 0, loc)
	events := []domain.Event{{Key: "undated"}, {Key: "dated", Date: "2026-11-26"}, {Key: "today", Date: "2026-11-27"}}
	if err := repo.CommitAnalysis(ctx, nil, events, nil); err != nil {
		t.Fatal(err)
	}
	sqlExec(t, path, "UPDATE events SET first_seen='2026-11-25T03:00:00Z'")
	events[0].Title = "Novo título"
	if err := repo.CommitAnalysis(ctx, nil, events[:1], nil); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		at    time.Time
		count int
	}{{now.Add(-time.Second), 3}, {now, 1}} {
		if err := repo.PruneExpiredEvents(ctx, check.at); err != nil {
			t.Fatal(err)
		}
		got, err := repo.Known(ctx)
		if err != nil || len(got) != check.count || (check.count == 1 && got[0].Key != "today") {
			t.Fatalf("at %v: %v, %v", check.at, got, err)
		}
	}
}

func TestIndependentWhatsAppGroupAnalysis(t *testing.T) {
	ctx := context.Background()
	repo, err := sqlite.Open(filepath.Join(t.TempDir(), "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	now := time.Now().UTC()
	event := domain.Event{Key: "meeting", Title: "Reunião", Status: "confirmed", Urgent: true}
	app := application.New(repo, fixedAnalyzer{events: []domain.Event{event}}, nil, time.UTC, "School")
	for _, group := range []string{"1@g.us", "2@g.us"} {
		if err := repo.SaveMessage(ctx, domain.Message{ID: group + "/same-id", GroupJID: group, At: now.Format(time.RFC3339), Text: "Reunião"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, group := range []string{"1@g.us", "2@g.us"} {
		batch, err := repo.Pending(ctx)
		if err != nil || len(batch) != 1 || batch[0].GroupJID != group {
			t.Fatalf("unexpected batch %v, %v", batch, err)
		}
		previous, err := repo.PreviousForGroup(ctx, group)
		if err != nil || len(previous) != 0 {
			t.Fatalf("unexpected context %v, %v", previous, err)
		}
		if err := app.Analyze(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	known, err := repo.Known(ctx)
	if err != nil || len(known) != 2 || known[0].GroupJID == known[1].GroupJID {
		t.Fatalf("events %v, %v", known, err)
	}
}

func TestTelegramGroupLabels(t *testing.T) {
	ctx := context.Background()
	repo, err := sqlite.Open(filepath.Join(t.TempDir(), "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	const jid = "1@g.us"
	now := time.Now().UTC()
	settings := domain.DefaultSettings("School", "UTC")
	settings.MonitorAllGroups = true
	ev := domain.Event{Key: "meeting", Title: "Reunião", Status: "confirmed", Urgent: true}
	for i, name := range []string{"", "Turma Azul", "Turma Verde"} {
		if name != "" {
			if err := repo.SaveGroupName(ctx, jid, name); err != nil {
				t.Fatal(err)
			}
		}
		id := fmt.Sprint(i)
		ev.Action = "Orientação " + id
		if err := repo.SaveMessage(ctx, domain.Message{ID: jid + "/" + id, GroupJID: jid, At: now.Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
		app := application.New(repo, fixedAnalyzer{events: []domain.Event{ev}}, nil, time.UTC, "School").WithSettings(settings)
		if err := app.Analyze(ctx, now); err != nil {
			t.Fatal(err)
		}
		n, err := repo.NextNotification(ctx)
		if err != nil || n == nil {
			t.Fatalf("notification missing: %v", err)
		}
		label := name
		if label == "" {
			label = jid
		}
		if !strings.Contains(n.Body, "Grupo: "+label) {
			t.Fatalf("missing group in alert: %s", n.Body)
		}
		if err := repo.MarkSent(ctx, n.ID); err != nil {
			t.Fatal(err)
		}
		body, err := application.SummaryBody(ctx, repo, settings, now)
		if err != nil || !strings.Contains(body, "Grupo: "+label) {
			t.Fatalf("summary: %s, %v", body, err)
		}
	}
}
