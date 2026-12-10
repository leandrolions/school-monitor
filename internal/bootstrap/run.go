package bootstrap

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"school-monitor/internal/adapters/sqlite"
	"syscall"
	"time"
	_ "time/tzdata"

	"school-monitor/internal/adapters/hermes"
	"school-monitor/internal/adapters/httpapi"
	"school-monitor/internal/adapters/whatsapp"
	"school-monitor/internal/domain"
)

func env(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}
func Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	mode := "monitor"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "monitor":
		return runMonitor(ctx)
	case "check-hermes":
		return checkHermes(ctx)
	case "hash-password":
		return hashPassword()
	case "backup":
		backupCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		path, err := backupDatabases(backupCtx, env("DATA_DIR", "./data"))
		if err != nil {
			return err
		}
		fmt.Println("Backup completed: " + path)
		return nil
	case "groups":
		dir := env("DATA_DIR", "./data")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		client, err := whatsapp.Open(ctx, filepath.Join(dir, "whatsapp.db"))
		if err != nil {
			return err
		}
		defer client.Close()
		if err = client.Connect(ctx); err != nil {
			return err
		}
		groups, err := client.Groups(ctx)
		if err != nil {
			return err
		}
		for _, g := range groups {
			fmt.Printf("%s\t%s\n", g.JID.String(), g.Name)
		}
		return nil
	default:
		return fmt.Errorf("usage: school-monitor [monitor|groups|check-hermes|hash-password|backup]")
	}
}

func checkHermes(ctx context.Context) error {
	loc, err := time.LoadLocation("America/Argentina/Buenos_Aires")
	if err != nil {
		return err
	}
	now := time.Now().In(loc)
	day := now.AddDate(0, 0, 2).Format("2006-01-02")
	cfg, err := hermes.EndpointFromEnv()
	if err != nil {
		return err
	}
	lookup := func(ctx context.Context) (string, error) {
		path, err := filepath.Abs(filepath.Join(env("DATA_DIR", "./data"), "monitor.db"))
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return "", nil
		} else if err != nil {
			return "", err
		}
		u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_busy_timeout=5000"}
		db, err := sql.Open("sqlite3", u.String())
		if err != nil {
			return "", err
		}
		defer db.Close()
		return sqlite.New(db).HermesKey(ctx)
	}
	analysis, err := hermes.NewWithStoredKey(cfg, httpapi.NewClient(), lookup).Extract(ctx, domain.AnalysisInput{
		Now: now.Format(time.RFC3339), NewMessages: []domain.Message{{ID: "synthetic-hermes-check", At: now.Format(time.RFC3339), Sender: "synthetic-test", Text: "Comunicado oficial de la escuela: reunión de padres el " + day + " a las 18:00. Confirmar asistencia."}}, Previous: []domain.Message{}, KnownEvents: []domain.Event{},
	})
	if err != nil {
		return err
	}
	if len(analysis.Events) != 1 || analysis.Events[0].Date != day || !domain.ShouldAlert(analysis.Events[0], now, loc) {
		return fmt.Errorf("Hermes responded but did not correctly identify the synthetic event")
	}
	fmt.Println("Hermes OK: valid JSON and a synthetic event identified within the 14-day window. No real messages were used.")
	return nil
}
