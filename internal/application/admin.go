package application

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"school-monitor/internal/domain"
)

var (
	ErrConflict      = errors.New("record changed; reload and try again")
	ErrNotFound      = errors.New("record not found")
	ErrDisabled      = errors.New("operation is disabled")
	ErrGroupRequired = errors.New("single-group mode requires GROUP_JID")
	ErrInvalid       = errors.New("invalid request")
)

type Filter struct {
	Query  string `json:"q"`
	From   string `json:"from"`
	To     string `json:"to"`
	Status string `json:"status"`
	Sender string `json:"sender"`
	Cursor int64  `json:"cursor"`
	Limit  int    `json:"limit"`
}

func (f *Filter) Validate(collection string) error {
	if f.Limit == 0 {
		f.Limit = 25
	}
	if f.Limit < 1 || f.Limit > 100 || f.Cursor < 0 || len(f.Query) > 500 || len(f.Sender) > 200 {
		return ErrInvalid
	}
	for _, s := range []string{f.From, f.To} {
		if s != "" {
			if _, err := time.Parse("2006-01-02", s); err != nil {
				return ErrInvalid
			}
		}
	}
	if f.From != "" && f.To != "" && f.From > f.To {
		return ErrInvalid
	}
	allowed := map[string]string{"events": "confirmed uncertain cancelled", "messages": "pending processed", "analyses": "running completed failed invalid interrupted", "notifications": "pending sent", "audit": ""}
	states, ok := allowed[collection]
	if !ok {
		return ErrInvalid
	}
	if f.Status != "" && !strings.Contains(" "+states+" ", " "+f.Status+" ") {
		return ErrInvalid
	}
	return nil
}

type Page struct {
	Items      []map[string]any `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

type Command struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Target     string `json:"target"`
	State      string `json:"state"`
	CreatedAt  string `json:"created_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Result     string `json:"result"`
}

type AdminStore interface {
	Settings(context.Context) (domain.Settings, error)
	SaveSettings(context.Context, domain.Settings, string) (domain.Settings, error)
	Search(context.Context, string, Filter) (Page, error)
	Detail(context.Context, string, string) (map[string]any, error)
	Counts(context.Context) (map[string]int, error)
	DeliveryStatus(context.Context) (map[string]any, error)
	CreateCommand(context.Context, string, string, string) (Command, error)
	Command(context.Context, int64) (Command, error)
	NextCommand(context.Context) (*Command, error)
	FinishCommand(context.Context, int64, string, string) error
	DeleteEvent(context.Context, string, string) error
	DeleteAllEvents(context.Context, string) (int, error)
	CreateSession(context.Context, string, time.Time) error
	HasSession(context.Context, string, time.Time) (bool, error)
	DeleteSession(context.Context, string) error
}

type Admin struct {
	store    AdminStore
	repo     Repository
	control  *Control
	groupJID string
}

func NewAdmin(store AdminStore, repo Repository, control *Control, groupJID string) *Admin {
	return &Admin{store, repo, control, groupJID}
}
func (a *Admin) Settings(ctx context.Context) (domain.Settings, error) { return a.store.Settings(ctx) }
func (a *Admin) SaveSettings(ctx context.Context, s domain.Settings) (domain.Settings, error) {
	if err := s.Validate(); err != nil {
		return s, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	if !s.MonitorAllGroups && !domain.ValidGroupJID(a.groupJID) {
		current, err := a.store.Settings(ctx)
		if err != nil {
			return s, err
		}
		if current.Revision != s.Revision {
			return s, ErrConflict
		}
		if current.MonitorAllGroups {
			return s, ErrGroupRequired
		}
	}
	return a.store.SaveSettings(ctx, s, "admin")
}
func (a *Admin) Search(ctx context.Context, collection string, f Filter) (Page, error) {
	if err := f.Validate(collection); err != nil {
		return Page{}, err
	}
	return a.store.Search(ctx, collection, f)
}
func (a *Admin) Detail(ctx context.Context, collection, id string) (map[string]any, error) {
	f := Filter{}
	if err := f.Validate(collection); err != nil {
		return nil, err
	}
	if id == "" || len(id) > 250 {
		return nil, ErrInvalid
	}
	return a.store.Detail(ctx, collection, id)
}
func (a *Admin) DeleteEvent(ctx context.Context, key string) error {
	if strings.TrimSpace(key) == "" || len(key) > 250 {
		return ErrInvalid
	}
	return a.store.DeleteEvent(ctx, key, "admin")
}
func (a *Admin) DeleteAllEvents(ctx context.Context) (int, error) {
	return a.store.DeleteAllEvents(ctx, "admin")
}
func (a *Admin) Overview(ctx context.Context, now time.Time) (map[string]any, error) {
	s, err := a.Settings(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := a.store.Counts(ctx)
	if err != nil {
		return nil, err
	}
	events, err := a.repo.Known(ctx)
	if err != nil {
		return nil, err
	}
	upcoming := []domain.Event{}
	for _, ev := range events {
		if len(upcoming) < 10 && summaryEligible(ev, now, s) {
			upcoming = append(upcoming, ev)
		}
	}
	recent, err := a.Search(ctx, "analyses", Filter{Limit: 5})
	if err != nil {
		return nil, err
	}
	last, err := a.Search(ctx, "analyses", Filter{Limit: 1, Status: "completed"})
	if err != nil {
		return nil, err
	}
	var success any
	if len(last.Items) > 0 {
		success = last.Items[0]
	}
	delivery, err := a.store.DeliveryStatus(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"runtime": a.control.Status(), "settings": s, "counts": counts, "upcoming_events": upcoming, "recent_analyses": recent.Items, "last_successful_analysis": success, "last_delivery_attempt": delivery}, nil
}
func (a *Admin) Preview(ctx context.Context, s domain.Settings, now time.Time) (string, error) {
	if err := s.Validate(); err != nil {
		return "", fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	return SummaryBody(ctx, a.repo, s, now)
}
func (a *Admin) RequestPairing() error {
	c := a.control
	if !c.Allowed() {
		return ErrDisabled
	}
	switch c.Status().Connection {
	case "unknown", "disconnected", "misconfigured":
		select {
		case c.reconnect <- struct{}{}:
		default:
		}
	}
	return nil
}
func (a *Admin) Connection() string { return a.control.Status().Connection }
func (a *Admin) Integrations(ctx context.Context) (map[string]any, error) {
	s, err := a.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return a.control.Integrations(s.Timezone), nil
}
func (a *Admin) Request(ctx context.Context, kind, target, key string) (Command, error) {
	if len(key) < 16 || len(key) > 128 {
		return Command{}, ErrInvalid
	}
	if !a.control.Allowed() {
		return Command{}, ErrDisabled
	}
	s, err := a.Settings(ctx)
	if err != nil {
		return Command{}, err
	}
	switch kind {
	case "retry":
		if !s.DeliveryEnabled {
			return Command{}, ErrDisabled
		}
		n, err := a.store.Detail(ctx, "notifications", target)
		if err != nil {
			return Command{}, err
		}
		if n["sent"] == float64(1) {
			return Command{}, ErrConflict
		}
	case "hermes_check":
		target = ""
	default:
		return Command{}, ErrInvalid
	}
	return a.store.CreateCommand(ctx, kind, target, key)
}
func (a *Admin) Command(ctx context.Context, id string) (Command, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n < 1 {
		return Command{}, ErrInvalid
	}
	return a.store.Command(ctx, n)
}
func (a *Admin) CreateSession(ctx context.Context, hash string, expires time.Time) error {
	return a.store.CreateSession(ctx, hash, expires)
}
func (a *Admin) HasSession(ctx context.Context, hash string, now time.Time) (bool, error) {
	return a.store.HasSession(ctx, hash, now)
}
func (a *Admin) DeleteSession(ctx context.Context, hash string) error {
	return a.store.DeleteSession(ctx, hash)
}

// SafeError keeps credentials, transport URLs, and message contents out of the UI.
func SafeError(err error) string {
	if err == nil {
		return ""
	}
	for _, known := range []error{ErrConflict, ErrNotFound, ErrDisabled, ErrInvalid} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	s := err.Error()
	for _, prefix := range []string{"external API returned HTTP ", "Hermes did not complete the analysis", "Hermes did not return valid JSON", "Hermes returned an empty response", "invalid event", "event is missing", "Telegram did not confirm delivery", "external API network request failed"} {
		if strings.HasPrefix(s, prefix) {
			if len(s) > 160 {
				s = s[:160]
			}
			return s
		}
	}
	return "Operation failed; check the server logs"
}
