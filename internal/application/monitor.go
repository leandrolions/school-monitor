package application

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"school-monitor/internal/domain"
)

type Monitor struct {
	repo      Repository
	analyzer  Analyzer
	notifier  Notifier
	loc       *time.Location
	groupName string
}

func New(repo Repository, analyzer Analyzer, notifier Notifier, loc *time.Location, groupName string) *Monitor {
	return &Monitor{repo: repo, analyzer: analyzer, notifier: notifier, loc: loc, groupName: groupName}
}
func (a *Monitor) Enqueue(ctx context.Context, id, body string) error {
	return a.repo.Enqueue(ctx, domain.Notification{ID: id, Body: body})
}
func (a *Monitor) Cycle(ctx context.Context, now time.Time) error {
	if err := a.flush(ctx); err != nil {
		return err
	}
	if err := a.Analyze(ctx, now); err != nil {
		return err
	}
	if err := a.Summary(ctx, now); err != nil {
		return err
	}
	return a.flush(ctx)
}
func (a *Monitor) Analyze(ctx context.Context, now time.Time) error {
	batch, err := a.repo.Pending(ctx)
	if err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	previous, err := a.repo.Previous(ctx)
	if err != nil {
		return err
	}
	known, err := a.repo.Known(ctx)
	if err != nil {
		return err
	}
	result, err := a.analyzer.Extract(ctx, domain.AnalysisInput{Now: now.Format(time.RFC3339), Previous: previous, NewMessages: batch, KnownEvents: known})
	if err != nil {
		return err
	}
	type eventIdentity struct{ title, date string }
	seen := map[eventIdentity]bool{}
	for _, ev := range known {
		seen[eventIdentity{title: ev.Title, date: ev.Date}] = true
	}
	notifications := []domain.Notification{}
	changed := []domain.Event{}
	for _, ev := range result.Events {
		if err := ev.Validate(a.loc); err != nil {
			return err
		}
		identity := eventIdentity{title: ev.Title, date: ev.Date}
		if seen[identity] {
			continue
		}
		seen[identity] = true
		changed = append(changed, ev)
		if domain.ShouldAlert(ev, now, a.loc) {
			payload, _ := json.Marshal(ev)
			body := fmt.Sprintf("🚨 School Monitor — %s\nData: %s\nO que fazer: %s", ev.Title, ev.Date, ev.Action)
			notifications = append(notifications, domain.Notification{ID: fmt.Sprintf("event-%x", sha256.Sum256(payload)), Body: body})
		}
	}
	return a.repo.CommitAnalysis(ctx, batch, changed, notifications)
}
func (a *Monitor) flush(ctx context.Context) error {
	for {
		item, err := a.repo.NextNotification(ctx)
		if err != nil {
			return err
		}
		if item == nil {
			return nil
		}
		if err = a.notifier.Send(ctx, item.Body); err != nil {
			return err
		}
		if err = a.repo.MarkSent(ctx, item.ID); err != nil {
			return err
		}
	}
}
