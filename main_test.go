package main

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"

	"school-monitor/internal/adapters/sqlite"
	"school-monitor/internal/adapters/whatsapp"
	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

type connectingGroupClient struct {
	authenticated bool
	waits         int
}

func (c *connectingGroupClient) WaitForConnection(time.Duration) bool {
	c.waits++
	// The first connection is replaced after pairing; the next is authenticated.
	if c.waits == 1 {
		return false
	}
	c.authenticated = true
	return true
}

func (c *connectingGroupClient) GetJoinedGroups(context.Context) ([]*types.GroupInfo, error) {
	if !c.authenticated {
		return nil, fmt.Errorf("websocket disconnected before info query returned response")
	}
	return []*types.GroupInfo{{}}, nil
}

func TestGroupsWaitsForAuthenticatedReconnect(t *testing.T) {
	client := &connectingGroupClient{}
	groups, err := whatsapp.JoinedGroupsWhenReady(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || client.waits < 2 {
		t.Fatal("group query ran before authenticated reconnect")
	}
}

func TestAlertWindow(t *testing.T) {
	loc, _ := time.LoadLocation("America/Argentina/Buenos_Aires")
	now := time.Date(2026, 11, 26, 23, 59, 0, 0, loc)
	for _, tc := range []struct {
		date   string
		urgent bool
		status string
		want   bool
	}{
		{"2026-11-25", false, "confirmed", false},
		{"2026-11-26", false, "confirmed", true},
		{"2026-12-10", false, "confirmed", true},
		{"2026-12-11", false, "confirmed", false},
		{"", false, "uncertain", false},
		{"", true, "uncertain", true},
		{"", false, "cancelled", true},
	} {
		if got := domain.ShouldAlert(domain.Event{Date: tc.date, Urgent: tc.urgent, Status: tc.status}, now, loc); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}
func TestDailySummaryPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE messages(at TEXT); CREATE TABLE events(key TEXT,payload TEXT); CREATE TABLE outbox(id TEXT PRIMARY KEY,body TEXT); CREATE TABLE state(key TEXT PRIMARY KEY,value TEXT);`)
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("America/Argentina/Buenos_Aires")
	now := time.Date(2026, 11, 26, 20, 59, 0, 0, loc)
	a := application.New(sqlite.New(db), nil, nil, loc, "3* Grado A")
	if err = a.Summary(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRow("SELECT count(*) FROM outbox").Scan(&n)
	if n != 0 {
		t.Fatal("summary sent before 21h")
	}
	if err = a.Summary(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a = application.New(sqlite.New(db), nil, nil, loc, "3* Grado A")
	if err = a.Summary(context.Background(), now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT count(*) FROM outbox").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("wanted 1 summary, got %d", n)
	}
}
