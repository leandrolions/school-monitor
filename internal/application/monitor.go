package application

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"school-monitor/internal/domain"
)

type Monitor struct {
	repo          Repository
	analyzer      Analyzer
	notifier      Notifier
	loc           *time.Location
	groupName     string
	settings      domain.Settings
	tracking      bool
	model, prompt string
}

func New(repo Repository, analyzer Analyzer, notifier Notifier, loc *time.Location, groupName string) *Monitor {
	return &Monitor{repo: repo, analyzer: analyzer, notifier: notifier, loc: loc, groupName: groupName, settings: domain.DefaultSettings(groupName, loc.String())}
}
func (a *Monitor) WithSettings(s domain.Settings) *Monitor {
	copy := *a
	copy.settings = s
	copy.loc = s.Location()
	copy.groupName = s.GroupDisplayName
	return &copy
}
func (a *Monitor) WithTracking(model, prompt string) *Monitor {
	copy := *a
	copy.tracking = true
	copy.model = model
	copy.prompt = prompt
	return &copy
}
func (a *Monitor) Enqueue(ctx context.Context, id, body string) error {
	return a.repo.Enqueue(ctx, domain.Notification{ID: id, Body: body})
}
func (a *Monitor) Cycle(ctx context.Context, now time.Time) error {
	if err := a.repo.PruneExpiredEvents(ctx, now.In(a.loc)); err != nil {
		return err
	}
	if a.settings.DeliveryEnabled {
		if err := a.flush(ctx); err != nil {
			return err
		}
	}
	if a.settings.AnalysisEnabled {
		if err := a.Analyze(ctx, now); err != nil {
			return err
		}
	}
	if a.settings.SummaryEnabled {
		if err := a.Summary(ctx, now); err != nil {
			return err
		}
	}
	if a.settings.DeliveryEnabled {
		return a.flush(ctx)
	}
	return nil
}
func (a *Monitor) Analyze(ctx context.Context, now time.Time) error {
	batch, err := a.repo.Pending(ctx)
	if err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	group := batch[0].GroupJID
	previous, err := a.repo.PreviousForGroup(ctx, group)
	if err != nil {
		return err
	}
	known, err := a.repo.Known(ctx)
	if err != nil {
		return err
	}
	scoped := make([]domain.Event, 0, len(known))
	for _, ev := range known {
		if ev.GroupJID == group {
			scoped = append(scoped, ev)
		}
	}
	known = scoped
	input := domain.AnalysisInput{Timezone: a.settings.Timezone, Now: now.In(a.loc).Format(time.RFC3339), Previous: previous, NewMessages: batch, KnownEvents: known}
	var runID int64
	var tracker AnalysisTracker
	decisions := []domain.AnalysisDecision{}
	if a.tracking {
		var ok bool
		tracker, ok = a.repo.(AnalysisTracker)
		if !ok {
			return fmt.Errorf("analysis tracking is not supported")
		}
		runID, err = tracker.BeginAnalysis(ctx, domain.AnalysisRecord{StartedAt: now.UTC().Format(time.RFC3339Nano), Input: input, SettingsRevision: a.settings.Revision, Model: a.model, Prompt: a.prompt, PromptVersion: fmt.Sprintf("%x", sha256.Sum256([]byte(a.prompt)))})
		if err != nil {
			return err
		}
	}
	fail := func(cause error, state string) error {
		if tracker != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if e := tracker.FailAnalysis(cleanup, runID, state, SafeError(cause), decisions); e != nil {
				return fmt.Errorf("record analysis failure: %w", e)
			}
		}
		return cause
	}
	result, err := a.analyzer.Extract(ctx, input)
	if err != nil {
		return fail(err, "failed")
	}
	original := map[string]bool{}
	for _, ev := range known {
		original[ev.Key] = true
	}
	latest := map[string]domain.Event{}
	order := []string{}
	notifications := []domain.Notification{}
	changed := []domain.Event{}
	for _, ev := range result.Events {
		if err := ev.Validate(a.loc); err != nil {
			decisions = append(decisions, domain.AnalysisDecision{Event: ev, Outcome: "rejected", Reason: "invalid_event"})
			return fail(err, "invalid")
		}
		if ev.Date != "" && ev.Date < now.In(a.loc).Format(time.DateOnly) {
			decisions = append(decisions, domain.AnalysisDecision{Event: ev, Outcome: "ignored", Reason: "expired"})
			continue
		}
		ev.GroupJID = group
		// Existing unprefixed keys belong to records created before migration.
		if group != "" && !original[ev.Key] && !strings.HasPrefix(ev.Key, group+"/") {
			ev.Key = group + "/" + ev.Key
		}

		idx := matchingEvent(known, ev)
		reason := "new_title_and_date"
		if idx >= 0 {
			old := known[idx]
			ev.Key = old.Key
			if ev.Title == old.Title && ev.Date == old.Date && ev.Action == old.Action && ev.Status == old.Status && ev.Urgent == old.Urgent {
				decisions = append(decisions, domain.AnalysisDecision{Event: ev, Outcome: "ignored", Reason: "duplicate_title_and_date"})
				continue
			}
			reason = "updated"
			known[idx] = ev
		} else {
			known = append(known, ev)
		}
		decisions = append(decisions, domain.AnalysisDecision{Event: ev, Outcome: "accepted", Reason: reason})
		if _, exists := latest[ev.Key]; !exists {
			order = append(order, ev.Key)
		}
		latest[ev.Key] = ev
	}
	for _, key := range order {
		ev := latest[key]
		changed = append(changed, ev)
		if a.settings.EventAlertsEnabled && (original[key] || domain.ShouldAlertWithin(ev, now, a.loc, a.settings.AlertWindowDays)) {
			payload, _ := json.Marshal(ev)
			prefix := "🚨 School Monitor"
			if original[key] {
				prefix = "🔄 School Monitor — Atualização"
			}
			body := fmt.Sprintf("%s — %s\nData: %s\nO que fazer: %s", prefix, ev.Title, ev.Date, ev.Action)
			if a.settings.MonitorAllGroups {
				label, err := a.repo.GroupLabel(ctx, ev.GroupJID)
				if err != nil {
					return fail(err, "failed")
				}
				body += "\nGrupo: " + label
			}
			if original[key] {
				body += "\nSituação: " + map[string]string{"confirmed": "confirmado", "uncertain": "a confirmar", "cancelled": "cancelado"}[ev.Status]
			}
			notifications = append(notifications, domain.Notification{ID: fmt.Sprintf("event-%x", sha256.Sum256(append(payload, batch[0].ID...))), Body: body, EventKey: ev.Key})
		}
	}
	if tracker != nil {
		if err = tracker.CommitTrackedAnalysis(ctx, runID, batch, changed, notifications, decisions); err != nil {
			return fail(err, "failed")
		}
		return nil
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
		if err = a.deliver(ctx, item); err != nil {
			return err
		}
	}
}

func (a *Monitor) deliver(ctx context.Context, item *domain.Notification) error {
	if !a.settings.DeliveryEnabled {
		return ErrDisabled
	}
	if a.notifier == nil {
		return ErrDisabled
	}
	if a.tracking {
		tracker, ok := a.repo.(DeliveryTracker)
		if !ok {
			return fmt.Errorf("delivery tracking is not supported")
		}
		attempt, err := tracker.BeginDelivery(ctx, item.ID)
		if err != nil {
			return err
		}
		err = a.notifier.Send(ctx, item.Body)
		state := "sent"
		if err != nil {
			state = "failed"
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if e := tracker.FinishDelivery(cleanup, attempt, item.ID, state, SafeError(err)); e != nil {
			return e
		}
		return err
	}
	if err := a.notifier.Send(ctx, item.Body); err != nil {
		return err
	}
	return a.repo.MarkSent(ctx, item.ID)
}
func (a *Monitor) Retry(ctx context.Context, id string) error {
	reader, ok := a.repo.(interface {
		PendingNotification(context.Context, string) (*domain.Notification, error)
	})
	if !ok {
		return ErrDisabled
	}
	n, err := reader.PendingNotification(ctx, id)
	if err != nil {
		return err
	}
	return a.deliver(ctx, n)
}

// Hermes resolves paraphrases to the known key. Also recognize reordered titles
// when extraction returns a fresh key for the same date.
func matchingEvent(known []domain.Event, ev domain.Event) int {
	for i, old := range known {
		if old.Key == ev.Key {
			return i
		}
	}
	title := normalizedTitle(ev.Title)
	for i, old := range known {
		if old.Date == ev.Date && title != "" && normalizedTitle(old.Title) == title {
			return i
		}
	}
	return -1
}

func normalizedTitle(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	sort.Strings(words)
	return strings.Join(words, " ")
}
