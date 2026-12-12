package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"school-monitor/internal/adapters/backoffice"
	"school-monitor/internal/adapters/hermes"
	"school-monitor/internal/adapters/sqlite"
	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

type analyzerFunc func(context.Context, domain.AnalysisInput) (domain.Analysis, error)

func (f analyzerFunc) Extract(ctx context.Context, in domain.AnalysisInput) (domain.Analysis, error) {
	return f(ctx, in)
}

type adminFixture struct {
	repo    *sqlite.Repository
	admin   *application.Admin
	control *application.Control
	path    string
}

func adminSetup(t *testing.T) *adminFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "monitor.db")
	repo, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	if err = repo.SeedSettings(context.Background(), domain.DefaultSettings("School", "America/Argentina/Buenos_Aires")); err != nil {
		t.Fatal(err)
	}
	c := application.NewControl(repo, true, map[string]any{"model": "test-model", "prompt": hermes.Prompt}, func(context.Context, domain.Settings, time.Time) error { return nil }, func(context.Context, domain.Settings) error { return nil }, func(context.Context, domain.Settings, string) error { return nil })
	return &adminFixture{repo: repo, admin: application.NewAdmin(repo, repo, c, "1@g.us"), control: c, path: path}
}
func mustSettings(t *testing.T, r *sqlite.Repository) domain.Settings {
	t.Helper()
	s, err := r.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func sqlExec(t *testing.T, path, q string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func mustMessage(t *testing.T, r *sqlite.Repository, id, at, text string) {
	t.Helper()
	if err := r.SaveMessage(context.Background(), domain.Message{ID: id, At: at, Sender: "parent", Text: text}); err != nil {
		t.Fatal(err)
	}
}

func TestBackofficeMigrationPreservesLegacyDataAndOldAccess(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	sqlExec(t, path, `CREATE TABLE messages(id TEXT PRIMARY KEY,at TEXT,sender TEXT,text TEXT,processed INTEGER DEFAULT 0);CREATE TABLE events(key TEXT PRIMARY KEY,payload TEXT);CREATE TABLE outbox(id TEXT PRIMARY KEY,body TEXT,sent INTEGER DEFAULT 0);CREATE TABLE state(key TEXT PRIMARY KEY,value TEXT);INSERT INTO messages VALUES('legacy','2026-11-27T10:00:00-03:00','parent','Reunión',1);INSERT INTO events VALUES('meeting','{"key":"meeting","title":"Reunião","date":"2026-11-28","status":"confirmed"}');INSERT INTO outbox VALUES('old-alert','Stored body',0);INSERT INTO state VALUES('summary','2026-11-26');`)
	r, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = r.SeedSettings(ctx, domain.DefaultSettings("Original", "UTC")); err != nil {
			t.Fatal(err)
		}
	}
	item, err := r.Detail(ctx, "notifications", "old-alert")
	if err != nil || item["created_at"] != nil || item["body"] != "Stored body" {
		t.Fatalf("legacy history fabricated or lost: %v %v", item, err)
	}
	old, err := r.Detail(ctx, "events", "meeting")
	if err != nil || len(old["history"].([]map[string]any)) != 0 {
		t.Fatalf("legacy provenance was fabricated: %v %v", old, err)
	}
	r.Close()
	r, err = sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = r.SeedSettings(ctx, domain.DefaultSettings("Replacement", "UTC")); err != nil {
		t.Fatal(err)
	}
	if s := mustSettings(t, r); s.GroupDisplayName != "Original" {
		t.Fatal("restart overwrote settings")
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	legacy := sqlite.New(db)
	known, err := legacy.Known(ctx)
	if err != nil || len(known) != 1 {
		t.Fatalf("old adapter cannot read migrated data: %v", err)
	}
	if err = legacy.CommitAnalysis(ctx, nil, []domain.Event{{Key: "new", Title: "New", Status: "confirmed"}}, []domain.Notification{{ID: "rollback-test", Body: "body"}}); err != nil {
		t.Fatalf("old application writes are incompatible: %v", err)
	}
	previous, err := legacy.Previous(ctx)
	if err != nil || len(previous) != 1 {
		t.Fatalf("messages lost: %v", err)
	}
}

func TestBackofficeMigrationFailureIsTransactional(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.db")
	sqlExec(t, path, `CREATE TABLE messages(id TEXT PRIMARY KEY,at TEXT,sender TEXT,text TEXT,processed INTEGER DEFAULT 0);INSERT INTO messages(id,text)VALUES('keep','preserve');CREATE TABLE event_revisions(wrong_column TEXT);`)
	if r, err := sqlite.Open(path); err == nil {
		r.Close()
		t.Fatal("expected migration failure")
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='schema_version'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial migration survived: %d %v", n, err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM messages WHERE id='keep'`).Scan(&n); err != nil || n != 1 {
		t.Fatal("legacy data changed on failed migration")
	}
}

func TestBackofficeSettingsValidateConflictAndAuditAtomicity(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	s := mustSettings(t, f.repo)
	s.AnalysisEnabled = false
	s.SummaryTime = "20:30"
	saved, err := f.admin.SaveSettings(ctx, s)
	if err != nil || saved.Revision != 2 {
		t.Fatalf("save failed: %v", err)
	}
	if _, err = f.admin.SaveSettings(ctx, s); !errors.Is(err, application.ErrConflict) {
		t.Fatal("stale setting update accepted")
	}
	for _, mutate := range []func(*domain.Settings){func(s *domain.Settings) { s.AlertWindowDays = 0 }, func(s *domain.Settings) { s.AlertWindowDays = 91 }, func(s *domain.Settings) { s.SummaryTime = "25:00" }, func(s *domain.Settings) { s.Timezone = "Unknown/Nowhere" }, func(s *domain.Settings) { s.GroupDisplayName = "   " }} {
		bad := saved
		mutate(&bad)
		if _, err = f.admin.SaveSettings(ctx, bad); !errors.Is(err, application.ErrInvalid) {
			t.Fatalf("invalid settings accepted: %+v %v", bad, err)
		}
	}
	log, err := f.admin.Search(ctx, "audit", application.Filter{})
	if err != nil || len(log.Items) != 1 {
		t.Fatalf("unexpected audit: %v %v", log, err)
	}
	sqlExec(t, f.path, `CREATE TRIGGER reject_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`)
	saved.DeliveryEnabled = false
	if _, err = f.admin.SaveSettings(ctx, saved); err == nil {
		t.Fatal("expected audit failure")
	}
	current := mustSettings(t, f.repo)
	if !current.DeliveryEnabled || current.Revision != 2 {
		t.Fatal("settings escaped audit transaction")
	}
}

func TestTrackedAnalysisPreservesDecisionsProvenanceAndDeliveryAttempts(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	s := mustSettings(t, f.repo)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	base := domain.Event{Key: "meeting", Title: "Reunião", Date: "2026-11-28", Status: "confirmed", Action: "Confirmar presença"}
	dup := base
	dup.Key = "unstable-model-key"
	mustMessage(t, f.repo, "new", now.Format(time.RFC3339), "Reunión mañana")
	sender := &recordingNotifier{}
	monitor := application.New(f.repo, fixedAnalyzer{[]domain.Event{base, dup}}, sender, time.UTC, "School").WithSettings(s).WithTracking("test-model", hermes.Prompt(s.Timezone))
	if err := monitor.Cycle(ctx, now); err != nil {
		t.Fatal(err)
	}
	runs, err := f.admin.Search(ctx, "analyses", application.Filter{})
	if err != nil || len(runs.Items) != 1 {
		t.Fatalf("missing history: %v %v", runs, err)
	}
	run, err := f.admin.Detail(ctx, "analyses", "1")
	if err != nil {
		t.Fatal(err)
	}
	decisions := run["decisions"].([]domain.AnalysisDecision)
	if run["state"] != "completed" || len(decisions) != 2 || decisions[1].Reason != "duplicate_title_and_date" {
		t.Fatalf("incorrect decisions: %v", run)
	}
	in := run["input"].(domain.AnalysisInput)
	if len(in.NewMessages) != 1 || in.Timezone != s.Timezone {
		t.Fatal("analysis inputs were lost")
	}
	event, err := f.admin.Detail(ctx, "events", base.Key)
	if err != nil || len(event["history"].([]map[string]any)) != 1 {
		t.Fatalf("missing provenance: %v %v", event, err)
	}
	notifications, err := f.admin.Search(ctx, "notifications", application.Filter{})
	if err != nil || len(notifications.Items) != 1 || len(sender.bodies) != 1 {
		t.Fatalf("duplicate saved or sent: %v %v", notifications, err)
	}
	notification, err := f.admin.Detail(ctx, "notifications", notifications.Items[0]["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if notification["sent"] != float64(1) || notification["run_id"] != float64(1) || len(notification["attempts"].([]map[string]any)) != 1 {
		t.Fatalf("missing delivery history: %v", notification)
	}
	if strings.Contains(sender.bodies[0], "Situação") || strings.Contains(sender.bodies[0], "Origem") {
		t.Fatal("technical fields leaked into family alert")
	}
}

func TestTrackedAnalysisRollsBackAndRecordsFailure(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	mustMessage(t, f.repo, "pending", now.Format(time.RFC3339), "Reunión")
	sqlExec(t, f.path, `CREATE TRIGGER reject_alert BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT,'queue failed'); END`)
	monitor := application.New(f.repo, fixedAnalyzer{[]domain.Event{{Key: "meeting", Title: "Meeting", Date: "2026-11-28", Status: "confirmed"}}}, nil, time.UTC, "School").WithSettings(mustSettings(t, f.repo)).WithTracking("test", "prompt")
	if err := monitor.Analyze(ctx, now); err == nil {
		t.Fatal("expected transaction failure")
	}
	pending, _ := f.repo.Pending(ctx)
	events, _ := f.repo.Known(ctx)
	if len(pending) != 1 || len(events) != 0 {
		t.Fatal("partial analysis escaped transaction")
	}
	run, err := f.admin.Detail(ctx, "analyses", "1")
	if err != nil || run["state"] != "failed" {
		t.Fatalf("failed run not recorded: %v %v", run, err)
	}
	sqlExec(t, f.path, `DROP TRIGGER reject_alert`)
	if err = monitor.Analyze(ctx, now); err != nil {
		t.Fatal(err)
	}
	event, _ := f.admin.Detail(ctx, "events", "meeting")
	history := event["history"].([]map[string]any)
	if len(history) != 1 || history[0]["run_id"] != float64(2) {
		t.Fatal("rolled-back revision survived")
	}
}

func TestAnalysisFailuresAreSanitizedAndInterruptedWorkRemainsPending(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	mustMessage(t, f.repo, "pending", "2026-11-27T12:00:00Z", "Original private text")
	monitor := application.New(f.repo, analyzerFunc(func(context.Context, domain.AnalysisInput) (domain.Analysis, error) {
		return domain.Analysis{}, errors.New("https://provider/?api_key=secret private message")
	}), nil, time.UTC, "School").WithTracking("test", "prompt")
	if err := monitor.Analyze(ctx, time.Now()); err == nil {
		t.Fatal("expected analysis failure")
	}
	run, err := f.admin.Detail(ctx, "analyses", "1")
	if err != nil || strings.Contains(run["error"].(string), "secret") {
		t.Fatalf("failure leaked a credential: %v %v", run, err)
	}
	id, err := f.repo.BeginAnalysis(ctx, domain.AnalysisRecord{StartedAt: time.Now().Format(time.RFC3339), Input: domain.AnalysisInput{}, Prompt: "prompt"})
	if err != nil {
		t.Fatal(err)
	}
	f.repo.Close()
	repo, err := sqlite.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	interrupted, err := repo.Detail(ctx, "analyses", fmt.Sprint(id))
	if err != nil || interrupted["state"] != "interrupted" {
		t.Fatalf("interrupted run not recovered: %v %v", interrupted, err)
	}
	pending, err := repo.Pending(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatal("interrupted input was lost")
	}
}

func TestSettingsSnapshotAndDashboardStayResponsiveDuringAnalysis(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	mustMessage(t, f.repo, "pending", now.Format(time.RFC3339), "Reunión")
	analyzer := analyzerFunc(func(ctx context.Context, input domain.AnalysisInput) (domain.Analysis, error) {
		close(entered)
		<-release
		return domain.Analysis{Events: []domain.Event{{Key: "meeting", Title: "Meeting", Date: "2026-11-28", Status: "confirmed"}}}, nil
	})
	snapshot := mustSettings(t, f.repo)
	sender := &recordingNotifier{}
	monitor := application.New(f.repo, analyzer, sender, time.UTC, "School").WithSettings(snapshot).WithTracking("test", "prompt")
	done := make(chan error, 1)
	go func() { done <- monitor.Cycle(ctx, now) }()
	<-entered
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	snapshot.AnalysisEnabled = false
	snapshot.EventAlertsEnabled = false
	if _, err := f.admin.SaveSettings(readCtx, snapshot); err != nil {
		close(release)
		t.Fatal(err)
	}
	if _, err := f.admin.Overview(readCtx, now); err != nil {
		close(release)
		t.Fatalf("dashboard blocked by network operation: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(sender.bodies) != 1 {
		t.Fatal("settings mutated the active cycle")
	}
	mustMessage(t, f.repo, "later", now.Format(time.RFC3339), "Later message")
	if err := application.New(f.repo, nil, sender, time.UTC, "School").WithSettings(mustSettings(t, f.repo)).Cycle(ctx, now); err != nil {
		t.Fatal(err)
	}
	pending, _ := f.repo.Pending(ctx)
	if len(pending) != 1 {
		t.Fatal("paused analysis consumed new input")
	}
}

func TestAlertCreationDeliveryAndSummaryPreviewAreIndependent(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 23, 0, 0, 0, time.UTC)
	s := mustSettings(t, f.repo)
	s.DeliveryEnabled = false
	s.SummaryEnabled = false
	s.EventAlertsEnabled = false
	mustMessage(t, f.repo, "input", now.Format(time.RFC3339), "Reunión")
	event := domain.Event{Key: "meeting", Title: "Meeting", Date: "2026-11-28", Status: "confirmed"}
	monitor := application.New(f.repo, fixedAnalyzer{[]domain.Event{event}}, &recordingNotifier{}, time.UTC, "School").WithSettings(s)
	if err := monitor.Cycle(ctx, now); err != nil {
		t.Fatal(err)
	}
	known, _ := f.repo.Known(ctx)
	n, _ := f.repo.NextNotification(ctx)
	if len(known) != 1 || n != nil {
		t.Fatal("alert toggle also prevented event storage or queued an alert")
	}
	body, err := f.admin.Preview(ctx, s, now)
	if err != nil || !strings.Contains(body, "Meeting") {
		t.Fatalf("preview missing eligible event: %s %v", body, err)
	}
	n, _ = f.repo.NextNotification(ctx)
	day, _ := f.repo.SummaryDay(ctx)
	if n != nil || day != "" {
		t.Fatal("preview had side effects")
	}
}

func TestSummaryLocalDaysAndTimezoneRevisit(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	s := mustSettings(t, f.repo)
	s.SummaryTime = "00:00"
	s.Timezone = "America/New_York"
	mustMessage(t, f.repo, "before", "2026-03-08T04:59:59Z", "before local day")
	mustMessage(t, f.repo, "inside", "2026-03-09T03:59:59Z", "inside 23-hour day")
	mustMessage(t, f.repo, "after", "2026-03-09T04:00:00Z", "next local day")
	now := time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC)
	body, err := f.admin.Preview(ctx, s, now)
	if err != nil || !strings.Contains(body, "Mensagens recebidas hoje: 1") {
		t.Fatalf("DST day boundaries incorrect: %s %v", body, err)
	}
	monitor := application.New(f.repo, nil, nil, time.UTC, "School").WithSettings(s)
	for _, day := range []int{8, 9, 8} {
		if err = monitor.Summary(ctx, time.Date(2026, 3, day, 12, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	page, err := f.admin.Search(ctx, "notifications", application.Filter{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("summary regenerated for revisited day: %v %v", page, err)
	}
}

func TestBackofficePaginationFiltersAndLegacySearch(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		mustMessage(t, f.repo, fmt.Sprint(i), "2026-11-27T00:30:00Z", "Message "+fmt.Sprint(i))
	}
	page, err := f.admin.Search(ctx, "messages", application.Filter{Limit: 2, From: "2026-11-26", To: "2026-11-26"})
	if err != nil || len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("pagination failed: %v %v", page, err)
	}
	first := page.Items[0]["id"]
	var cursor int64
	fmt.Sscan(page.NextCursor, &cursor)
	second, err := f.admin.Search(ctx, "messages", application.Filter{Limit: 2, Cursor: cursor})
	if err != nil || len(second.Items) != 2 || second.Items[0]["id"] == first {
		t.Fatalf("cursor repeated items: %v %v", second, err)
	}
	for _, filter := range []application.Filter{{Limit: 101}, {Status: "bogus"}, {From: "not-a-date"}, {Cursor: -1}} {
		if _, err = f.admin.Search(ctx, "messages", filter); !errors.Is(err, application.ErrInvalid) {
			t.Fatal("invalid filter accepted")
		}
	}
	empty, err := f.admin.Search(ctx, "messages", application.Filter{From: "2026-11-27", To: "2026-11-27"})
	if err != nil || len(empty.Items) != 0 {
		t.Fatal("date filter ignored operational timezone")
	}
}

var hashOnce sync.Once
var testPasswordHash string

func passwordHash(t *testing.T) string {
	t.Helper()
	hashOnce.Do(func() {
		hash, err := bcrypt.GenerateFromPassword([]byte("a-long-test-password"), 10)
		if err != nil {
			panic(err)
		}
		testPasswordHash = string(hash)
	})
	return testPasswordHash
}

type httpFixture struct {
	*adminFixture
	server *httptest.Server
	client *http.Client
	cookie *http.Cookie
	csrf   string
}

func httpSetup(t *testing.T) *httpFixture {
	t.Helper()
	f := adminSetup(t)
	h, err := backoffice.New(f.admin, backoffice.Config{PasswordHash: passwordHash(t), SessionSecret: strings.Repeat("s", 32), SaveHermesKey: f.repo.SaveHermesKey, HasHermesKey: func(ctx context.Context) (bool, error) { v, err := f.repo.HermesKey(ctx); return v != "", err }, PairingCode: func() string { return "synthetic-pairing-code" }})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	return &httpFixture{adminFixture: f, server: server, client: server.Client()}
}
func (f *httpFixture) request(t *testing.T, method, path string, body any, withAuth bool) (int, map[string]any, []*http.Cookie) {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, err := http.NewRequest(method, f.server.URL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.server.URL)
	if withAuth && f.cookie != nil {
		req.AddCookie(f.cookie)
		req.Header.Set("X-CSRF-Token", f.csrf)
	}
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var data map[string]any
	if err = json.NewDecoder(res.Body).Decode(&data); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, data, res.Cookies()
}
func (f *httpFixture) login(t *testing.T) {
	t.Helper()
	status, data, cookies := f.request(t, "POST", "/api/admin/login", map[string]string{"password": "a-long-test-password"}, false)
	if status != 200 || len(cookies) != 1 {
		t.Fatalf("login failed: %d %v", status, data)
	}
	f.cookie = cookies[0]
	f.csrf = data["csrf_token"].(string)
}

func TestBackofficeAuthenticationCSRFAndSessionRevocation(t *testing.T) {
	f := httpSetup(t)
	if status, _, _ := f.request(t, "GET", "/api/admin/settings", nil, false); status != 401 {
		t.Fatalf("unauthenticated request returned %d", status)
	}
	if status, _, _ := f.request(t, "PUT", "/api/admin/settings", domain.DefaultSettings("Injected", "UTC"), false); status != 401 {
		t.Fatal("unauthenticated write accepted")
	}
	f.login(t)
	if !f.cookie.Secure || !f.cookie.HttpOnly || f.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe session cookie")
	}
	status, data, _ := f.request(t, "GET", "/api/admin/settings", nil, true)
	if status != 200 || data["group_display_name"] != "School" {
		t.Fatalf("authenticated read failed: %d %v", status, data)
	}
	good := f.csrf
	f.csrf = "wrong"
	if status, _, _ := f.request(t, "PUT", "/api/admin/settings", domain.DefaultSettings("Bad", "UTC"), true); status != 403 {
		t.Fatal("invalid CSRF token accepted")
	}
	f.csrf = good
	if status, _, _ := f.request(t, "POST", "/api/admin/logout", map[string]string{}, true); status != 200 {
		t.Fatal("logout failed")
	}
	if status, _, _ := f.request(t, "GET", "/api/admin/settings", nil, true); status != 401 {
		t.Fatal("revoked session accepted")
	}
}

func TestBackofficeHTTPSOriginExpiryAndRateLimit(t *testing.T) {
	f := httpSetup(t)
	f.login(t)
	req, _ := http.NewRequest("PUT", f.server.URL+"/api/admin/settings", strings.NewReader(`{}`))
	req.AddCookie(f.cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", f.csrf)
	req.Header.Set("Origin", "https://attacker.example")
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatal("cross-origin write accepted")
	}
	sum := sha256.Sum256([]byte(f.cookie.Value))
	sqlExec(t, f.path, `UPDATE admin_sessions SET expires_at='2000-01-01T00:00:00Z' WHERE token_hash=?`, hex.EncodeToString(sum[:]))
	if status, _, _ := f.request(t, "GET", "/api/admin/settings", nil, true); status != 401 {
		t.Fatal("expired session accepted")
	}
	for i := 0; i < 5; i++ {
		status, _, _ := f.request(t, "POST", "/api/admin/login", map[string]string{"password": "wrong-password"}, false)
		if i == 4 && status != 429 {
			t.Fatalf("login not rate limited: %d", status)
		}
	}
	h, err := backoffice.New(f.admin, backoffice.Config{PasswordHash: passwordHash(t), SessionSecret: strings.Repeat("s", 32)})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "http://panel/backoffice/login", nil)
	r.RemoteAddr = "192.168.1.20:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 426 {
		t.Fatal("plain HTTP unexpectedly allowed")
	}
	h, err = backoffice.New(f.admin, backoffice.Config{PasswordHash: passwordHash(t), SessionSecret: strings.Repeat("s", 32), AllowPrivateHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("explicit private HTTP not allowed")
	}
	r.RemoteAddr = "203.0.113.5:1234"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 426 {
		t.Fatal("public HTTP accepted")
	}
}

func TestBackofficeHTTPWorkflowsAndSafeContent(t *testing.T) {
	f := httpSetup(t)
	f.login(t)
	ctx := context.Background()
	s := mustSettings(t, f.repo)
	s.SummaryTime = "20:30"
	s.AnalysisEnabled = false
	status, _, _ := f.request(t, "PUT", "/api/admin/settings", s, true)
	if status != 200 {
		t.Fatalf("setting save failed: %d", status)
	}
	if status, _, _ := f.request(t, "PUT", "/api/admin/settings", s, true); status != 409 {
		t.Fatal("HTTP revision conflict missing")
	}
	mustMessage(t, f.repo, "unsafe", "2026-11-27T12:00:00Z", `<script>alert('private')</script>`)
	status, data, _ := f.request(t, "GET", "/api/admin/messages/unsafe", nil, true)
	if status != 200 || data["text"] != `<script>alert('private')</script>` {
		t.Fatal("original message was modified")
	}
	s = mustSettings(t, f.repo)
	status, _, _ = f.request(t, "POST", "/api/admin/summary-preview", s, true)
	if status != 200 {
		t.Fatalf("preview failed: %d", status)
	}
	if n, _ := f.repo.NextNotification(ctx); n != nil {
		t.Fatal("preview enqueued a message")
	}
	for _, path := range []string{"/api/admin/overview", "/api/admin/events", "/api/admin/messages", "/api/admin/analyses", "/api/admin/notifications", "/api/admin/integrations", "/api/admin/audit"} {
		if status, _, _ := f.request(t, "GET", path, nil, true); status != 200 {
			t.Fatalf("query %s failed: %d", path, status)
		}
	}
	for _, section := range []string{"", "events", "messages", "analyses", "notifications", "settings", "integrations", "audit"} {
		req, _ := http.NewRequest("GET", f.server.URL+"/backoffice/"+section, nil)
		req.AddCookie(f.cookie)
		res, err := f.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !bytes.Contains(body, []byte("School Monitor")) || bytes.Contains(body, []byte("alert('private')")) {
			t.Fatalf("unsafe or broken template %s: %d", section, res.StatusCode)
		}
	}
}

func TestCommandsAreIdempotentSerializedAndRespectConsent(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	var calls atomic.Int32
	control := application.NewControl(f.repo, true, nil, func(context.Context, domain.Settings, time.Time) error { return nil }, func(context.Context, domain.Settings) error { calls.Add(1); return nil }, func(ctx context.Context, s domain.Settings, id string) error {
		calls.Add(1)
		return f.repo.MarkSent(ctx, id)
	})
	admin := application.NewAdmin(f.repo, f.repo, control, "1@g.us")
	if err := f.repo.Enqueue(ctx, domain.Notification{ID: "pending", Body: "queued"}); err != nil {
		t.Fatal(err)
	}
	key := "repeat-request-key-123"
	a, err := admin.Request(ctx, "retry", "pending", key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := admin.Request(ctx, "retry", "pending", key)
	if err != nil || a.ID != b.ID {
		t.Fatal("duplicate command was inserted")
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = control.Step(ctx, time.Now()) }()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("command executed %d times", calls.Load())
	}
	if _, err = admin.Request(ctx, "retry", "pending", "sent-request-key-456"); !errors.Is(err, application.ErrConflict) {
		t.Fatal("sent notification retry accepted")
	}
	cmd, err := f.repo.Command(ctx, a.ID)
	if err != nil || cmd.State != "completed" {
		t.Fatalf("command outcome missing: %v %v", cmd, err)
	}
	before, _ := f.repo.Counts(ctx)
	if _, err = admin.Request(ctx, "hermes_check", "", "synthetic-request-789"); err != nil {
		t.Fatal(err)
	}
	if err = control.Step(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	after, _ := f.repo.Counts(ctx)
	if before["events"] != after["events"] || before["sent_notifications"] != after["sent_notifications"] {
		t.Fatal("synthetic check changed monitored data")
	}
	blocked := application.NewControl(f.repo, false, nil, nil, nil, nil)
	blockedAdmin := application.NewAdmin(f.repo, f.repo, blocked, "1@g.us")
	if _, err = blockedAdmin.Request(ctx, "hermes_check", "", "disabled-request-key"); !errors.Is(err, application.ErrDisabled) {
		t.Fatal("external consent bypassed")
	}
	if err = blocked.Step(ctx, time.Now()); err != nil || blocked.Status().Processing != "paused" {
		t.Fatal("disabled worker did not remain available and paused")
	}
	if _, err = blockedAdmin.Overview(ctx, time.Now()); err != nil {
		t.Fatalf("disabled worker blocked dashboard: %v", err)
	}
}

func TestActivePromptUsesOperationalTimezone(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	s := mustSettings(t, f.repo)
	s.Timezone = "Europe/London"
	if _, err := f.admin.SaveSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	data, err := f.admin.Integrations(ctx)
	if err != nil || !strings.Contains(data["prompt"].(string), "Europe/London") || strings.Contains(data["prompt"].(string), "Buenos Aires") {
		t.Fatal("active prompt did not use current settings")
	}
}

func TestHTTPCommandRequiresIdempotencyKey(t *testing.T) {
	f := httpSetup(t)
	f.login(t)
	status, _, _ := f.request(t, "POST", "/api/admin/integrations/hermes-check", map[string]string{}, true)
	if status != 400 {
		t.Fatalf("command without idempotency key returned %d", status)
	}
}

func TestQueryPreservesEncodedIdentifiers(t *testing.T) {
	f := httpSetup(t)
	f.login(t)
	id := "message/with spaces"
	mustMessage(t, f.repo, id, "2026-11-27T12:00:00Z", "private")
	status, _, _ := f.request(t, "GET", "/api/admin/messages/"+url.PathEscape(id), nil, true)
	if status != 200 {
		t.Fatalf("encoded record identifier returned %d", status)
	}
}

func TestIntegrationCredentialsInBackoffice(t *testing.T) {
	f := httpSetup(t)
	const keyPath = "/api/admin/integrations/hermes-key"
	const qrPath = "/api/admin/integrations/whatsapp-pairing"
	input := map[string]string{"key": "synthetic-stored-token"}
	if status, _, _ := f.request(t, "PUT", keyPath, input, false); status != 401 {
		t.Fatal(status)
	}
	if status, _, _ := f.request(t, "GET", qrPath, nil, false); status != 401 {
		t.Fatal(status)
	}
	f.login(t)
	if status, response, _ := f.request(t, "PUT", keyPath, input, true); status != 200 || len(response) != 1 || response["saved"] != true {
		t.Fatal("key save failed")
	}
	if status, response, _ := f.request(t, "GET", "/api/admin/integrations", nil, true); status != 200 || response["hermes_key_saved"] != true || strings.Contains(fmt.Sprint(response), input["key"]) {
		t.Fatal("incorrect credential status")
	}
	if status, response, _ := f.request(t, "GET", qrPath, nil, true); status != 200 || !strings.HasPrefix(fmt.Sprint(response["image"]), "data:image/png;base64,") {
		t.Fatal("missing pairing image")
	}
	repo, err := sqlite.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	key, err := repo.HermesKey(context.Background())
	if err != nil || key != input["key"] {
		t.Fatal("credential did not persist")
	}
}

func TestCollectiveModeRequiresGroupToSwitchBack(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	s := mustSettings(t, f.repo)
	s.MonitorAllGroups = true
	saved, err := f.admin.SaveSettings(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	saved.MonitorAllGroups = false
	for _, jid := range []string{"", "@g.us", "1@s.whatsapp.net"} {
		admin := application.NewAdmin(f.repo, f.repo, f.control, jid)
		if _, err = admin.SaveSettings(ctx, saved); !errors.Is(err, application.ErrGroupRequired) {
			t.Fatalf("jid %q: %v", jid, err)
		}
		if actual := mustSettings(t, f.repo); !actual.MonitorAllGroups || actual.Revision != saved.Revision {
			t.Fatal("invalid transition was persisted")
		}
	}
	if _, err = f.admin.SaveSettings(ctx, saved); err != nil {
		t.Fatal(err)
	}
}

func TestRenamingGroupRespectsRetryDelay(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	now := time.Now()
	attempts := 0
	c := application.NewControl(f.repo, true, nil, func(context.Context, domain.Settings, time.Time) error { attempts++; return errors.New("offline") }, nil, nil)
	if c.Step(ctx, now) == nil {
		t.Fatal("expected cycle failure")
	}
	s := mustSettings(t, f.repo)
	s.GroupDisplayName = "Updated"
	if _, err := f.admin.SaveSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := c.Step(ctx, now.Add(time.Second)); err != nil || attempts != 1 {
		t.Fatal("premature retry", err)
	}
	if c.Step(ctx, now.Add(time.Minute)) == nil || attempts != 2 {
		t.Fatal("scheduled retry skipped")
	}
}

func TestSummaryIncludesEarlierGroupsAfterModeChange(t *testing.T) {
	f := adminSetup(t)
	ctx := context.Background()
	now := time.Now()
	s := mustSettings(t, f.repo)
	s.MonitorAllGroups = true
	s, err := f.admin.SaveSettings(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"1@g.us", "2@g.us"} {
		if err := f.repo.SaveMessage(ctx, domain.Message{GroupJID: group, ID: group + "/1", At: now.Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	s.MonitorAllGroups = false
	s, err = f.admin.SaveSettings(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	body, err := f.admin.Preview(ctx, s, now)
	if err != nil || !strings.Contains(body, "Atividade total do monitor") || !strings.Contains(body, "Mensagens recebidas hoje: 2") || strings.Contains(body, "Grupo: "+s.GroupDisplayName) {
		t.Fatalf("incorrect aggregate: %s, %v", body, err)
	}
}

func TestMigrationSeparatesUnverifiedGroupAssignments(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v3.db")
	r, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	sqlExec(t, path, `DELETE FROM schema_version WHERE version=4;
 INSERT INTO messages(id,group_jid,processed,at,sender,text) VALUES('legacy','2@g.us',1,'2026-12-01','parent','old'),('2@g.us/new','2@g.us',1,'2026-12-02','parent','new');
 INSERT INTO events(key,payload) VALUES('meeting','{"key":"meeting","group_jid":"2@g.us"}'),('2@g.us/new','{"key":"2@g.us/new","group_jid":"2@g.us"}');`)
	r, err = sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for group, id := range map[string]string{"": "legacy", "2@g.us": "2@g.us/new"} {
		rows, err := r.PreviousForGroup(ctx, group)
		if err != nil || len(rows) != 1 || rows[0].ID != id {
			t.Fatalf("context %s: %v %v", group, rows, err)
		}
	}
	events, err := r.Known(ctx)
	if err != nil || len(events) != 2 || events[0].GroupJID != "2@g.us" || events[1].GroupJID != "" {
		t.Fatalf("events: %v %v", events, err)
	}
}
