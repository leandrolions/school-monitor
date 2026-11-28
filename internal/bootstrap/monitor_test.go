package bootstrap

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestBackupPreservesWALContentsWithoutMigratingSource(t *testing.T) {
	dir := t.TempDir()
	connections := []*sql.DB{}
	for _, name := range []string{"monitor.db", "whatsapp.db"} {
		db, err := sql.Open("sqlite3", filepath.Join(dir, name)+"?_journal_mode=WAL")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err = db.Exec(`CREATE TABLE preserved(value TEXT);INSERT INTO preserved VALUES('committed WAL content')`); err != nil {
			t.Fatal(err)
		}
		connections = append(connections, db)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	target, err := backupDatabases(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(target, "manifest.json")); err != nil {
		t.Fatal("backup completion manifest missing")
	}
	for _, name := range []string{"monitor.db", "whatsapp.db"} {
		copy, err := sql.Open("sqlite3", filepath.Join(target, name))
		if err != nil {
			t.Fatal(err)
		}
		var value string
		err = copy.QueryRow(`SELECT value FROM preserved`).Scan(&value)
		copy.Close()
		if err != nil || value != "committed WAL content" {
			t.Fatalf("backup missed WAL content: %v", err)
		}
	}
	var n int
	if err = connections[0].QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='schema_version'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("backup migrated the production database")
	}
}

func TestBackofficeAvailableWithoutExternalConsentOrIntegrationConfiguration(t *testing.T) {
	for _, allowed := range []string{"no", "yes"} {
		t.Run(allowed, func(t *testing.T) {
			hash, err := bcrypt.GenerateFromPassword([]byte("a-long-test-password"), 10)
			if err != nil {
				t.Fatal(err)
			}
			for key, value := range map[string]string{"DATA_DIR": t.TempDir(), "TZ": "UTC", "BACKOFFICE_ENABLED": "yes", "BACKOFFICE_DEV_HTTP": "yes", "BACKOFFICE_ALLOW_HTTP": "no", "BACKOFFICE_TLS_CERT": "", "BACKOFFICE_TLS_KEY": "", "BACKOFFICE_TRUSTED_PROXIES": "", "BACKOFFICE_ADMIN_PASSWORD_HASH": string(hash), "BACKOFFICE_SESSION_SECRET": strings.Repeat("s", 32), "ALLOW_EXTERNAL_PROCESSING": allowed, "GROUP_JID": "", "TELEGRAM_TOKEN": "", "TELEGRAM_CHAT_ID": "", "HERMES_BASE_URL": "", "HERMES_API_KEY_FILE": ""} {
				t.Setenv(key, value)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := listener.Addr().String()
			listener.Close()
			t.Setenv("BACKOFFICE_ADDR", addr)
			client := &http.Client{Timeout: time.Second}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- runMonitor(ctx) }()
			t.Cleanup(func() {
				client.CloseIdleConnections()
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(12 * time.Second):
					t.Error("monitor shutdown timed out")
				}
			})
			base := "http://" + addr
			deadline := time.Now().Add(3 * time.Second)
			for {
				res, err := client.Get(base + "/healthz")
				if err == nil {
					res.Body.Close()
					if res.StatusCode == 200 {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("backoffice did not start")
				}
				time.Sleep(10 * time.Millisecond)
			}
			req, _ := http.NewRequest("POST", base+"/api/admin/login", bytes.NewBufferString(`{"password":"a-long-test-password"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", base)
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode != 200 || len(res.Cookies()) != 1 {
				t.Fatal("backoffice login failed")
			}
			req, _ = http.NewRequest("GET", base+"/api/admin/overview", nil)
			req.AddCookie(res.Cookies()[0])
			res, err = client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var data struct {
				Runtime struct{ Connection, Processing string }
			}
			if err = json.NewDecoder(res.Body).Decode(&data); err != nil {
				t.Fatal(err)
			}
			if allowed == "no" && data.Runtime.Processing != "paused" {
				t.Fatalf("external consent was not respected: %+v", data)
			}
			if allowed == "yes" && data.Runtime.Connection != "misconfigured" {
				t.Fatalf("configuration error was not exposed: %+v", data)
			}
		})
	}
}
