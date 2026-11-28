package bootstrap

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/mattn/go-sqlite3"
)

// backupDatabases uses SQLite snapshots, including committed WAL pages. It does
// not open the application repository or apply migrations to the source files.
func backupDatabases(ctx context.Context, dir string) (string, error) {
	target := filepath.Join(dir, "backups", time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.MkdirAll(target, 0700); err != nil {
		return "", err
	}
	checksums := map[string]string{}
	for _, name := range []string{"monitor.db", "whatsapp.db"} {
		source := filepath.Join(dir, name)
		if _, err := os.Stat(source); err != nil {
			return "", fmt.Errorf("backup requires existing %s", name)
		}
		destination := filepath.Join(target, name)
		if err := snapshotDatabase(ctx, source, destination); err != nil {
			return "", fmt.Errorf("backup %s: %w", name, err)
		}
		if err := os.Chmod(destination, 0600); err != nil {
			return "", err
		}
		file, err := os.Open(destination)
		if err != nil {
			return "", err
		}
		hash := sha256.New()
		_, err = io.Copy(hash, file)
		file.Close()
		if err != nil {
			return "", err
		}
		checksums[name] = hex.EncodeToString(hash.Sum(nil))
	}
	manifest, _ := json.MarshalIndent(map[string]any{"created_at": time.Now().UTC().Format(time.RFC3339), "sha256": checksums, "format": "sqlite-online-backup-v1"}, "", "  ")
	if err := os.WriteFile(filepath.Join(target, "manifest.json"), manifest, 0600); err != nil {
		return "", err
	}
	return target, nil
}

func snapshotDatabase(ctx context.Context, source, destination string) error {
	u := url.URL{Scheme: "file", Path: source, RawQuery: "mode=ro"}
	src, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer src.Close()
	src.SetMaxOpenConns(1)
	dest, err := sql.Open("sqlite3", destination)
	if err != nil {
		return err
	}
	defer dest.Close()
	dest.SetMaxOpenConns(1)
	sourceConn, err := src.Conn(ctx)
	if err != nil {
		return err
	}
	defer sourceConn.Close()
	destConn, err := dest.Conn(ctx)
	if err != nil {
		return err
	}
	defer destConn.Close()
	err = destConn.Raw(func(rawDest any) error {
		return sourceConn.Raw(func(rawSource any) error {
			backup, err := rawDest.(*sqlite3.SQLiteConn).Backup("main", rawSource.(*sqlite3.SQLiteConn), "main")
			if err != nil {
				return err
			}
			defer backup.Close()
			for {
				done, err := backup.Step(256)
				if err != nil {
					return err
				}
				if done {
					return nil
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(10 * time.Millisecond):
				}
			}
		})
	})
	if err != nil {
		return err
	}
	var integrity string
	if err = destConn.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("backup integrity check failed")
	}
	return nil
}
