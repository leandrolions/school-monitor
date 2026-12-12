package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/types"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"
	"school-monitor/internal/adapters/backoffice"
	"school-monitor/internal/adapters/hermes"
	"school-monitor/internal/adapters/httpapi"
	"school-monitor/internal/adapters/sqlite"
	"school-monitor/internal/adapters/telegram"
	"school-monitor/internal/adapters/whatsapp"
	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

func runMonitor(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	allowed := os.Getenv("ALLOW_EXTERNAL_PROCESSING") == "yes"
	webEnabled := os.Getenv("BACKOFFICE_ENABLED") == "yes"
	if !allowed && !webEnabled {
		log.Print("School Monitor paused: external processing is disabled. Enable the backoffice for local administration.")
		<-ctx.Done()
		return nil
	}
	dir := env("DATA_DIR", "./data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	repo, err := sqlite.Open(filepath.Join(dir, "monitor.db"))
	if err != nil {
		return err
	}
	defer repo.Close()
	if err = repo.SeedSettings(ctx, domain.DefaultSettings(env("GROUP_NAME", "3* Grado A"), env("TZ", "America/Argentina/Buenos_Aires"))); err != nil {
		return err
	}
	groupJID := os.Getenv("GROUP_JID")
	cfg, cfgErr := hermes.EndpointFromEnv()
	httpClient := httpapi.NewClient()
	analyzer := hermes.NewWithStoredKey(cfg, httpClient, repo.HermesKey)
	monitor := application.New(repo, analyzer, telegram.New(os.Getenv("TELEGRAM_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"), httpClient), time.UTC, "")
	newMonitor := func(s domain.Settings) *application.Monitor {
		return monitor.WithSettings(s).WithTracking(cfg.Model, hermes.Prompt(s.Timezone))
	}
	var pairing struct {
		sync.RWMutex
		code    string
		expires time.Time
	}
	var wa *whatsapp.Client
	var control *application.Control
	startupQueued := false
	configurationError := func(all bool) error {
		for _, key := range []string{"TELEGRAM_TOKEN", "TELEGRAM_CHAT_ID"} {
			if os.Getenv(key) == "" {
				return fmt.Errorf("set the %s environment variable", key)
			}
		}
		if !all && !domain.ValidGroupJID(groupJID) {
			return fmt.Errorf("GROUP_JID must identify an @g.us group")
		}
		return cfgErr
	}
	var checkedSingleGroup, loadedAllNames bool
	ensureConnection := func(ctx context.Context, all bool) error {
		if err := configurationError(all); err != nil {
			control.Connection("misconfigured")
			return err
		}
		if wa != nil && wa.State() == "connected" && ((all && loadedAllNames) || (!all && checkedSingleGroup)) {
			return nil
		}
		control.Connection("connecting")
		if wa == nil {
			checkedSingleGroup, loadedAllNames = false, false
			var err error
			wa, err = whatsapp.Open(ctx, filepath.Join(dir, "whatsapp.db"))
			if err != nil {
				control.Connection("disconnected")
				return err
			}
			wa.Observe(control.Connection)
			wa.ObserveGroupNames(func(jid types.JID, name string) {
				s, err := repo.Settings(ctx)
				if err == nil && (s.MonitorAllGroups || jid.String() == groupJID) {
					err = repo.SaveGroupName(ctx, jid.String(), name)
				}
				if err != nil && ctx.Err() == nil {
					log.Print("failed to store WhatsApp group name: ", err)
				}
			})
			wa.ListenDynamic(ctx, groupJID, repo.Settings, repo.SaveMessage)
			// whatsmeow keeps the socket and its reconnect loop attached to the
			// context passed to Connect. Use the monitor lifetime here; a short
			// startup timeout would disconnect the socket immediately after
			// pairing and prevent the authenticated connection from completing.
			if webEnabled {
				err = wa.ConnectWithQR(ctx, func(code string, valid time.Duration) {
					pairing.Lock()
					defer pairing.Unlock()
					pairing.code = code
					pairing.expires = time.Now().Add(valid)
				})
			} else {
				err = wa.Connect(ctx)
			}
			if err != nil {
				wa.Close()
				wa = nil
				control.Connection("disconnected")
				return err
			}
		}
		groups, err := wa.Groups(ctx)
		if err != nil {
			wa.Close()
			wa = nil
			control.Connection("disconnected")
			return err
		}
		for _, g := range groups {
			if all || g.JID.String() == groupJID {
				if err := repo.SaveGroupName(ctx, g.JID.String(), g.Name); err != nil {
					return err
				}
			}
		}
		loadedAllNames = all
		if all {
			checkedSingleGroup = false
			control.Connection("connected")
			return nil
		}
		found := false
		for _, group := range groups {
			if group.JID.String() == groupJID {
				found = true
				log.Printf("Monitoring %s", group.Name)
				break
			}
		}
		if !found {
			wa.Close()
			wa = nil
			control.Connection("misconfigured")
			return fmt.Errorf("GROUP_JID was not found among the account's groups")
		}
		checkedSingleGroup = true
		control.Connection("connected")
		return nil
	}
	metadata := map[string]any{"model": cfg.Model, "endpoint": cfg.Endpoint, "prompt": hermes.Prompt, "telegram_configured": os.Getenv("TELEGRAM_TOKEN") != "" && os.Getenv("TELEGRAM_CHAT_ID") != ""}
	control = application.NewControl(repo, allowed, metadata, func(ctx context.Context, s domain.Settings, now time.Time) error {
		if err := ensureConnection(ctx, s.MonitorAllGroups); err != nil {
			return err
		}
		app := newMonitor(s)
		if !startupQueued {
			b := make([]byte, 8)
			if _, err := rand.Read(b); err != nil {
				return err
			}
			scope := s.GroupDisplayName
			if s.MonitorAllGroups {
				scope = "Todos os grupos"
			}
			if err := app.Enqueue(ctx, "startup-"+hex.EncodeToString(b), "School Monitor iniciado. Grupo: "+scope); err != nil {
				return err
			}
			startupQueued = true
		}
		return app.Cycle(ctx, now)
	}, func(ctx context.Context, s domain.Settings) error {
		if cfgErr != nil {
			return cfgErr
		}
		return syntheticCheck(ctx, analyzer, s)
	}, func(ctx context.Context, s domain.Settings, id string) error {
		if os.Getenv("TELEGRAM_TOKEN") == "" || os.Getenv("TELEGRAM_CHAT_ID") == "" {
			return fmt.Errorf("Telegram configuration is incomplete")
		}
		return newMonitor(s).Retry(ctx, id)
	})
	admin := application.NewAdmin(repo, repo, control, groupJID)
	var server *http.Server
	serverErrors := make(chan error, 1)
	if webEnabled {
		dev := os.Getenv("BACKOFFICE_DEV_HTTP") == "yes"
		privateHTTP := os.Getenv("BACKOFFICE_ALLOW_HTTP") == "yes"
		addr := env("BACKOFFICE_ADDR", "127.0.0.1:8080")
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("invalid BACKOFFICE_ADDR")
		}
		if dev {
			ip := net.ParseIP(host)
			if ip == nil || !ip.IsLoopback() {
				return fmt.Errorf("development HTTP must bind to a loopback address")
			}
		}
		var proxies []string
		if raw := os.Getenv("BACKOFFICE_TRUSTED_PROXIES"); raw != "" {
			proxies = strings.Split(raw, ",")
		}
		cert, key := os.Getenv("BACKOFFICE_TLS_CERT"), os.Getenv("BACKOFFICE_TLS_KEY")
		if (cert == "") != (key == "") {
			return fmt.Errorf("configure both BACKOFFICE_TLS_CERT and BACKOFFICE_TLS_KEY")
		}
		if !dev && !privateHTTP && cert == "" && len(proxies) == 0 {
			return fmt.Errorf("configure backoffice TLS or an explicit trusted HTTPS proxy")
		}
		handler, err := backoffice.New(admin, backoffice.Config{SaveHermesKey: repo.SaveHermesKey, HasHermesKey: func(ctx context.Context) (bool, error) { v, err := repo.HermesKey(ctx); return v != "", err }, PairingCode: func() string {
			pairing.RLock()
			defer pairing.RUnlock()
			if time.Now().Before(pairing.expires) {
				return pairing.code
			}
			return ""
		}, PasswordHash: os.Getenv("BACKOFFICE_ADMIN_PASSWORD_HASH"), SessionSecret: os.Getenv("BACKOFFICE_SESSION_SECRET"), DevelopmentHTTP: dev, AllowPrivateHTTP: privateHTTP, TrustedProxies: proxies})
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		server = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
		go func() {
			var err error
			if cert != "" {
				err = server.ServeTLS(listener, cert, key)
			} else {
				err = server.Serve(listener)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				serverErrors <- err
			}
		}()
		log.Printf("Backoffice listening on %s", addr)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if wa != nil {
				wa.Close()
			}
		}()
		control.Run(ctx, func(err error) { log.Print(err) })
	}()
	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-serverErrors:
	}
	cancel()
	if server != nil {
		shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			if runErr == nil {
				runErr = err
			}
		}
		stop()
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		return fmt.Errorf("monitor worker did not stop within the shutdown timeout")
	}
	return runErr
}

func syntheticCheck(ctx context.Context, analyzer application.Analyzer, s domain.Settings) error {
	now := time.Now().In(s.Location())
	day := now.AddDate(0, 0, 2).Format("2006-01-02")
	result, err := analyzer.Extract(ctx, domain.AnalysisInput{Now: now.Format(time.RFC3339), Timezone: s.Timezone, NewMessages: []domain.Message{{ID: "synthetic-hermes-check", At: now.Format(time.RFC3339), Sender: "synthetic-test", Text: "Comunicado oficial de la escuela: reunión de padres el " + day + " a las 18:00. Confirmar asistencia."}}, Previous: []domain.Message{}, KnownEvents: []domain.Event{}})
	if err != nil {
		return err
	}
	if len(result.Events) != 1 || result.Events[0].Date != day {
		return fmt.Errorf("Hermes did not identify the synthetic event")
	}
	return result.Events[0].Validate(s.Location())
}

func hashPassword() error {
	var password []byte
	var err error
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Administrator password: ")
		password, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
	} else {
		password, err = io.ReadAll(io.LimitReader(os.Stdin, 74))
		password = []byte(strings.TrimSuffix(strings.TrimSuffix(string(password), "\n"), "\r"))
	}
	if err != nil {
		return err
	}
	if len(password) < 12 || len(password) > 72 {
		return fmt.Errorf("password must contain 12 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword(password, 12)
	clear(password)
	if err != nil {
		return err
	}
	fmt.Println(string(hash))
	return nil
}
