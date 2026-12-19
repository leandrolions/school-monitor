package backoffice

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"rsc.io/qr"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"school-monitor/internal/application"
	"school-monitor/internal/domain"
)

//go:embed web/*
var assets embed.FS

type Config struct {
	SaveHermesKey    func(context.Context, string) error
	HasHermesKey     func(context.Context) (bool, error)
	PairingCode      func() string
	PasswordHash     string
	SessionSecret    string
	DevelopmentHTTP  bool
	AllowPrivateHTTP bool
	TrustedProxies   []string
}
type loginWindow struct {
	count int
	until time.Time
}
type Server struct {
	admin    *application.Admin
	config   Config
	mux      *http.ServeMux
	template *template.Template
	mu       sync.Mutex
	logins   map[string]loginWindow
	global   loginWindow
	proxies  []*net.IPNet
}
type authKey struct{}

func New(admin *application.Admin, cfg Config) (*Server, error) {
	cost, err := bcrypt.Cost([]byte(cfg.PasswordHash))
	if err != nil || cost < 10 || cost > 16 {
		return nil, fmt.Errorf("BACKOFFICE_ADMIN_PASSWORD_HASH must be a bcrypt hash with cost between 10 and 16")
	}
	if len(cfg.SessionSecret) < 32 {
		return nil, fmt.Errorf("BACKOFFICE_SESSION_SECRET must contain at least 32 characters")
	}
	s := &Server{admin: admin, config: cfg, mux: http.NewServeMux(), logins: map[string]loginWindow{}}
	for _, cidr := range cfg.TrustedProxies {
		_, network, err := net.ParseCIDR(strings.TrimSpace(cidr))
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy CIDR")
		}
		s.proxies = append(s.proxies, network)
	}
	s.template, err = template.ParseFS(assets, "web/page.html")
	if err != nil {
		return nil, err
	}
	static, _ := fs.Sub(assets, "web")
	staticHandler := http.StripPrefix("/backoffice/assets/", http.FileServer(http.FS(static)))
	s.mux.Handle("GET /backoffice/assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backoffice/assets/app.js" && r.URL.Path != "/backoffice/assets/style.css" {
			http.NotFound(w, r)
			return
		}
		staticHandler.ServeHTTP(w, r)
	}))
	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/backoffice/", http.StatusSeeOther) })
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	s.mux.HandleFunc("GET /backoffice/login", s.loginPage)
	s.mux.HandleFunc("POST /api/admin/login", s.login)
	s.mux.Handle("POST /api/admin/logout", s.auth(http.HandlerFunc(s.logout)))
	s.mux.Handle("GET /backoffice/{$}", s.auth(http.HandlerFunc(s.page)))
	s.mux.Handle("GET /backoffice/{section}", s.auth(http.HandlerFunc(s.page)))
	s.mux.Handle("GET /api/admin/overview", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := s.admin.Overview(r.Context(), time.Now())
		respond(w, v, err)
	})))
	s.mux.Handle("GET /api/admin/settings", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := s.admin.Settings(r.Context())
		respond(w, v, err)
	})))
	s.mux.Handle("PUT /api/admin/settings", s.auth(http.HandlerFunc(s.saveSettings)))
	s.mux.Handle("POST /api/admin/summary-preview", s.auth(http.HandlerFunc(s.preview)))
	s.mux.Handle("PUT /api/admin/integrations/hermes-key", s.auth(http.HandlerFunc(s.saveHermesKey)))
	s.mux.Handle("POST /api/admin/integrations/whatsapp-pairing", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respond(w, map[string]bool{"requested": true}, s.admin.RequestPairing())
	})))
	s.mux.Handle("GET /api/admin/integrations/whatsapp-pairing", s.auth(http.HandlerFunc(s.pairing)))
	s.mux.Handle("GET /api/admin/integrations", s.auth(http.HandlerFunc(s.integrations)))
	s.mux.Handle("POST /api/admin/integrations/hermes-check", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.command(w, r, "hermes_check", "") })))
	s.mux.Handle("DELETE /api/admin/events/{id}", s.auth(http.HandlerFunc(s.deleteEvent)))
	s.mux.Handle("DELETE /api/admin/events", s.auth(http.HandlerFunc(s.deleteAllEvents)))
	s.mux.Handle("POST /api/admin/notifications/{id}/retry", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.command(w, r, "retry", r.PathValue("id")) })))
	s.mux.Handle("GET /api/admin/commands/{id}", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := s.admin.Command(r.Context(), r.PathValue("id"))
		respond(w, v, err)
	})))
	s.mux.Handle("GET /api/admin/{collection}", s.auth(http.HandlerFunc(s.search)))
	s.mux.Handle("GET /api/admin/{collection}/{id}", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := s.admin.Detail(r.Context(), r.PathValue("collection"), r.PathValue("id"))
		respond(w, v, err)
	})))
	return s, nil
}

func clientIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}
func (s *Server) secure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	ip := clientIP(r)
	if s.config.DevelopmentHTTP && ip != nil && ip.IsLoopback() {
		return true
	}
	if s.config.AllowPrivateHTTP && ip != nil && (ip.IsPrivate() || ip.IsLoopback()) {
		return true
	}
	if r.Header.Get("X-Forwarded-Proto") == "https" {
		for _, proxy := range s.proxies {
			if proxy.Contains(ip) {
				return true
			}
		}
	}
	return false
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	if r.URL.Path != "/healthz" && !s.secure(r) {
		writeError(w, 426, "https_required", "HTTPS is required for backoffice access")
		return
	}
	s.mux.ServeHTTP(w, r)
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
func respond(w http.ResponseWriter, v any, err error) {
	if err == nil {
		writeJSON(w, 200, v)
		return
	}
	status, code := 500, "operation_failed"
	switch {
	case errors.Is(err, application.ErrGroupRequired):
		status, code = 400, "single_group_required"
	case errors.Is(err, application.ErrInvalid):
		status, code = 400, "invalid_request"
	case errors.Is(err, application.ErrConflict):
		status, code = 409, "conflict"
	case errors.Is(err, application.ErrNotFound):
		status, code = 404, "not_found"
	case errors.Is(err, application.ErrDisabled):
		status, code = 409, "operation_disabled"
	}
	writeError(w, status, code, application.SafeError(err))
}
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return application.ErrInvalid
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return application.ErrInvalid
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return application.ErrInvalid
	}
	return nil
}
func (s *Server) sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := clientIP(r)
	return u.Scheme == "http" && ip != nil && ((s.config.DevelopmentHTTP && ip.IsLoopback()) || (s.config.AllowPrivateHTTP && (ip.IsPrivate() || ip.IsLoopback())))
}
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
func (s *Server) csrf(token string) string {
	mac := hmac.New(sha256.New, []byte(s.config.SessionSecret))
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Server) cookie(token string, expires time.Time) *http.Cookie {
	return &http.Cookie{Name: "school_admin", Value: token, Path: "/", Expires: expires, MaxAge: 12 * 60 * 60, HttpOnly: true, Secure: !s.config.DevelopmentHTTP && !s.config.AllowPrivateHTTP, SameSite: http.SameSiteStrictMode}
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("school_admin")
		valid := false
		if err == nil && len(cookie.Value) == 64 {
			valid, err = s.admin.HasSession(r.Context(), tokenHash(cookie.Value), time.Now())
		}
		if err != nil && err != http.ErrNoCookie {
			respond(w, nil, err)
			return
		}
		if !valid {
			if strings.HasPrefix(r.URL.Path, "/backoffice/") {
				http.Redirect(w, r, "/backoffice/login", 303)
			} else {
				writeError(w, 401, "unauthorized", "Authentication is required")
			}
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if !s.sameOrigin(r) || !hmac.Equal([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.csrf(cookie.Value))) {
				writeError(w, 403, "csrf_rejected", "Request origin or CSRF token is invalid")
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authKey{}, cookie.Value)))
	})
}
func (s *Server) allowLogin(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	ip := clientIP(r).String()
	for key, v := range s.logins {
		if now.After(v.until) {
			delete(s.logins, key)
		}
	}
	if now.After(s.global.until) {
		s.global = loginWindow{until: now.Add(5 * time.Minute)}
	}
	if s.global.count >= 100 {
		return false
	}
	s.global.count++
	v, exists := s.logins[ip]
	if !exists {
		if len(s.logins) >= 1000 {
			return false
		}
		v.until = now.Add(5 * time.Minute)
	}
	if v.count >= 5 {
		return false
	}
	v.count++
	s.logins[ip] = v
	return true
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		writeError(w, 403, "csrf_rejected", "Request origin is invalid")
		return
	}
	if !s.allowLogin(r) {
		w.Header().Set("Retry-After", "300")
		writeError(w, 429, "rate_limited", "Too many login attempts; try again later")
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if err := decodeBody(w, r, &input); err != nil {
		respond(w, nil, err)
		return
	}
	if len(input.Password) > 72 || bcrypt.CompareHashAndPassword([]byte(s.config.PasswordHash), []byte(input.Password)) != nil {
		writeError(w, 401, "invalid_credentials", "Invalid credentials")
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		respond(w, nil, err)
		return
	}
	token := hex.EncodeToString(b)
	expires := time.Now().Add(12 * time.Hour)
	if err := s.admin.CreateSession(r.Context(), tokenHash(token), expires); err != nil {
		respond(w, nil, err)
		return
	}
	http.SetCookie(w, s.cookie(token, expires))
	writeJSON(w, 200, map[string]string{"csrf_token": s.csrf(token)})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	token := r.Context().Value(authKey{}).(string)
	if err := s.admin.DeleteSession(r.Context(), tokenHash(token)); err != nil {
		respond(w, nil, err)
		return
	}
	cookie := s.cookie("", time.Unix(0, 0))
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) render(w http.ResponseWriter, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.template.Execute(w, data); err != nil {
		return
	}
}
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, map[string]any{"Login": true, "Title": "Acesso ao painel"})
}
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	section := r.PathValue("section")
	titles := map[string]string{"": "Visão geral", "events": "Eventos", "messages": "Mensagens", "analyses": "Análises", "notifications": "Notificações", "settings": "Configurações", "integrations": "Integrações", "audit": "Atividade administrativa"}
	title, ok := titles[section]
	if !ok {
		http.NotFound(w, r)
		return
	}
	token := r.Context().Value(authKey{}).(string)
	s.render(w, map[string]any{"Title": title, "Section": section, "CSRF": s.csrf(token)})
}
func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var input domain.Settings
	if err := decodeBody(w, r, &input); err != nil {
		respond(w, nil, err)
		return
	}
	v, err := s.admin.SaveSettings(r.Context(), input)
	respond(w, v, err)
}
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var input domain.Settings
	if err := decodeBody(w, r, &input); err != nil {
		respond(w, nil, err)
		return
	}
	body, err := s.admin.Preview(r.Context(), input, time.Now())
	respond(w, map[string]string{"body": body}, err)
}
func (s *Server) integrations(w http.ResponseWriter, r *http.Request) {
	v, err := s.admin.Integrations(r.Context())
	if err != nil {
		respond(w, nil, err)
		return
	}
	settings, err := s.admin.Settings(r.Context())
	if err != nil {
		respond(w, nil, err)
		return
	}
	if s.config.HasHermesKey != nil {
		saved, err := s.config.HasHermesKey(r.Context())
		if err != nil {
			respond(w, nil, err)
			return
		}
		v["hermes_key_saved"] = saved
	}
	v["operational_timezone"] = settings.Timezone
	respond(w, v, nil)
}
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := application.Filter{Query: q.Get("q"), From: q.Get("from"), To: q.Get("to"), Status: q.Get("status"), Sender: q.Get("sender")}
	if q.Get("cursor") != "" {
		n, err := strconv.ParseInt(q.Get("cursor"), 10, 64)
		if err != nil {
			respond(w, nil, application.ErrInvalid)
			return
		}
		f.Cursor = n
	}
	if q.Get("limit") != "" {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil {
			respond(w, nil, application.ErrInvalid)
			return
		}
		f.Limit = n
	}
	v, err := s.admin.Search(r.Context(), r.PathValue("collection"), f)
	respond(w, v, err)
}
func (s *Server) deleteEvent(w http.ResponseWriter, r *http.Request) {
	if err := s.admin.DeleteEvent(r.Context(), r.PathValue("id")); err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
func (s *Server) deleteAllEvents(w http.ResponseWriter, r *http.Request) {
	n, err := s.admin.DeleteAllEvents(r.Context())
	if err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": n})
}
func (s *Server) command(w http.ResponseWriter, r *http.Request, kind, target string) {
	v, err := s.admin.Request(r.Context(), kind, target, r.Header.Get("Idempotency-Key"))
	if err != nil {
		respond(w, nil, err)
		return
	}
	writeJSON(w, 202, v)
}

func (s *Server) saveHermesKey(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Key string `json:"key"`
	}
	if err := decodeBody(w, r, &input); err != nil {
		respond(w, nil, application.ErrInvalid)
		return
	}
	key := strings.TrimSpace(input.Key)
	if key == "" || len(key) > 8192 || strings.ContainsAny(key, "\r\n") {
		respond(w, nil, application.ErrInvalid)
		return
	}
	if s.config.SaveHermesKey == nil {
		respond(w, nil, application.ErrDisabled)
		return
	}
	respond(w, map[string]bool{"saved": true}, s.config.SaveHermesKey(r.Context(), key))
}
func (s *Server) pairing(w http.ResponseWriter, r *http.Request) {
	result := map[string]string{}
	if s.config.PairingCode != nil {
		if code := s.config.PairingCode(); code != "" {
			image, err := qr.Encode(code, qr.M)
			if err != nil {
				respond(w, nil, err)
				return
			}
			result["image"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(image.PNG())
		}
	}
	result["connection"] = s.admin.Connection()
	respond(w, result, nil)
}
