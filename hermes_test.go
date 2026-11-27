package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"school-monitor/internal/adapters/hermes"
	"school-monitor/internal/adapters/sqlite"
	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

func TestHermesRequestUsesConfiguredBackendAndKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer hermes-test-key" {
			t.Error("wrong Hermes endpoint or credential")
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["model"] != "hermes-agent" || body["stream"] != false {
			t.Error("wrong Hermes model or streaming mode")
		}
		if _, exists := body["response_format"]; exists {
			t.Error("provider-specific JSON mode leaked into Hermes request")
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"choices": []interface{}{map[string]interface{}{"finish_reason": "stop", "message": map[string]string{"content": "```json\n{\"events\":[]}\n```"}}}})
	}))
	defer server.Close()
	t.Setenv("HERMES_BASE_URL", server.URL+"/v1")
	t.Setenv("HERMES_API_KEY", "hermes-test-key")
	t.Setenv("HERMES_API_KEY_FILE", "")
	t.Setenv("HERMES_MODEL", "hermes-agent")
	t.Setenv("OPENAI_API_KEY", "must-never-be-sent")
	cfg, err := hermes.ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	a := hermes.New(cfg, server.Client())
	result, err := a.Extract(context.Background(), domain.AnalysisInput{NewMessages: []domain.Message{}})
	if err != nil || result.Events == nil || len(result.Events) != 0 {
		t.Fatalf("Hermes reply rejected: %v", err)
	}
}

func TestHermesIncompleteAnalysisKeepsMessagesPending(t *testing.T) {
	for _, tc := range []struct{ name, content, finish string }{
		{"missing_events", `{}`, "stop"},
		{"null_events", `{"events":null}`, "stop"},
		{"malformed_json", `not JSON`, "stop"},
		{"truncated", `{"events":[]}`, "length"},
		{"failed_agent", `{"events":[]}`, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]interface{}{"choices": []interface{}{map[string]interface{}{"finish_reason": tc.finish, "message": map[string]string{"content": tc.content}}}})
			}))
			defer server.Close()
			t.Setenv("HERMES_BASE_URL", server.URL+"/v1")
			t.Setenv("HERMES_API_KEY_FILE", "")
			db, err := sql.Open("sqlite3", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			_, err = db.Exec(`CREATE TABLE messages(id TEXT PRIMARY KEY, at TEXT, sender TEXT, text TEXT, processed INTEGER DEFAULT 0); CREATE TABLE events(key TEXT PRIMARY KEY,payload TEXT); INSERT INTO messages(id,at,sender,text) VALUES('fixture','2026-11-26T12:00:00-03:00','test','Reunión mañana');`)
			if err != nil {
				t.Fatal(err)
			}
			loc, _ := time.LoadLocation("America/Argentina/Buenos_Aires")
			cfg, err := hermes.ConfigFromEnv()
			if err != nil {
				t.Fatal(err)
			}
			a := application.New(sqlite.New(db), hermes.New(cfg, server.Client()), nil, loc, "test")
			if err := a.Analyze(context.Background(), time.Now().In(loc)); err == nil {
				t.Fatal("incomplete analysis accepted")
			}
			var processed int
			if err := db.QueryRow("SELECT processed FROM messages WHERE id='fixture'").Scan(&processed); err != nil || processed != 0 {
				t.Fatalf("pending message lost: processed=%d, err=%v", processed, err)
			}
		})
	}
}

func TestHermesRequiresAPIURLAndNeverFallsBackToOpenAI(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "legacy-key")
	t.Setenv("HERMES_API_KEY_FILE", "")
	for _, base := range []string{"", "http://localhost:9119/sessions", "http://localhost:9119/models", "http://user:password@localhost/v1", "http://localhost/v1?key=secret"} {
		t.Setenv("HERMES_BASE_URL", base)
		if _, err := hermes.ConfigFromEnv(); err == nil {
			t.Fatalf("invalid API URL accepted: %s", base)
		}
	}
	t.Setenv("HERMES_BASE_URL", "http://hermes-school:8642/v1/")
	cfg, err := hermes.ConfigFromEnv()
	if err != nil || !strings.HasSuffix(cfg.Endpoint, "/v1/chat/completions") {
		t.Fatal("valid Hermes endpoint rejected")
	}
}
