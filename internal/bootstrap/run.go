package bootstrap

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"school-monitor/internal/adapters/hermes"
	"school-monitor/internal/adapters/httpapi"
	"school-monitor/internal/adapters/sqlite"
	"school-monitor/internal/adapters/telegram"
	"school-monitor/internal/adapters/whatsapp"
	"school-monitor/internal/application"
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
	if mode == "check-hermes" {
		return checkHermes(ctx)
	}
	if mode != "monitor" && mode != "groups" {
		return fmt.Errorf("usage: school-monitor [monitor|groups|check-hermes]")
	}
	loc, err := time.LoadLocation(env("TZ", "America/Argentina/Buenos_Aires"))
	if err != nil {
		return err
	}
	dir := env("DATA_DIR", "./data")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if mode == "monitor" {
		if os.Getenv("ALLOW_EXTERNAL_PROCESSING") != "yes" {
			log.Print("School Monitor paused: external processing is disabled. No connections to WhatsApp, Hermes, or Telegram will be started. Configure credentials and confirm consent before enabling processing.")
			<-ctx.Done()
			return nil
		}
		for _, k := range []string{"GROUP_JID", "TELEGRAM_TOKEN", "TELEGRAM_CHAT_ID"} {
			if os.Getenv(k) == "" {
				return fmt.Errorf("set the %s environment variable", k)
			}
		}
		if _, err := hermes.ConfigFromEnv(); err != nil {
			return err
		}
		if !strings.HasSuffix(os.Getenv("GROUP_JID"), "@g.us") {
			return fmt.Errorf("GROUP_JID must identify an @g.us group")
		}
	}
	wa, err := whatsapp.Open(ctx, filepath.Join(dir, "whatsapp.db"))
	if err != nil {
		return err
	}
	defer wa.Close()
	var app *application.Monitor
	if mode == "monitor" {
		repo, err := sqlite.Open(filepath.Join(dir, "monitor.db"))
		if err != nil {
			return err
		}
		defer repo.Close()
		cfg, err := hermes.ConfigFromEnv()
		if err != nil {
			return err
		}
		client := httpapi.NewClient()
		app = application.New(repo, hermes.New(cfg, client), telegram.New(os.Getenv("TELEGRAM_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"), client), loc, env("GROUP_NAME", "3* Grado A"))
		wa.Listen(ctx, os.Getenv("GROUP_JID"), loc, repo.SaveMessage)
	}
	if err = wa.Connect(ctx); err != nil {
		return err
	}
	groups, err := wa.Groups(ctx)
	if err != nil {
		return err
	}
	if mode == "groups" {
		for _, g := range groups {
			fmt.Printf("%s\t%s\n", g.JID.String(), g.Name)
		}
		return nil
	}
	found := false
	for _, g := range groups {
		if g.JID.String() == os.Getenv("GROUP_JID") {
			found = true
			log.Printf("Monitoring %s (%s)", g.Name, g.JID.String())
		}
	}
	if !found {
		return fmt.Errorf("GROUP_JID was not found among the account's groups")
	}
	if err = app.Enqueue(ctx, "startup-"+time.Now().Format("20060102150405"), "School Monitor iniciado. Grupo: "+env("GROUP_NAME", "3* Grado A")); err != nil {
		return err
	}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		if e := app.Cycle(ctx, time.Now().In(loc)); e != nil && ctx.Err() == nil {
			log.Print("monitor cycle failed; retrying in 30s: ", e)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func checkHermes(ctx context.Context) error {
	loc, err := time.LoadLocation("America/Argentina/Buenos_Aires")
	if err != nil {
		return err
	}
	now := time.Now().In(loc)
	day := now.AddDate(0, 0, 2).Format("2006-01-02")
	cfg, err := hermes.ConfigFromEnv()
	if err != nil {
		return err
	}
	analysis, err := hermes.New(cfg, httpapi.NewClient()).Extract(ctx, domain.AnalysisInput{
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
