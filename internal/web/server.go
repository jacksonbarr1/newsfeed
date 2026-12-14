// Package web serves the reading UI, login pages and admin UI.
package web

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
	"github.com/jacksonbarr1/newsfeed/internal/sources"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Server is the HTTP application.
type Server struct {
	DB      *sql.DB
	Auth    *auth.Service
	Log     *slog.Logger
	Version string
	// Fetch fetches one source now (the collector's FetchOne). Nil in tests that
	// don't set it: a retry then only schedules the fetch for the next minute.
	Fetch func(context.Context, sources.Source)
	pages map[string]*template.Template
}

// New parses templates and returns a server.
func New(d *sql.DB, a *auth.Service, log *slog.Logger, version string) (*Server, error) {
	s := &Server{DB: d, Auth: a, Log: log, Version: version, pages: map[string]*template.Template{}}
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		base := strings.TrimPrefix(n, "templates/")
		if base == "layout.html" || strings.HasPrefix(base, "_") {
			continue
		}
		t, err := template.New("").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/_*.html", n)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", base, err)
		}
		s.pages[strings.TrimSuffix(base, ".html")] = t
	}
	return s, nil
}

var funcs = template.FuncMap{
	"ago": func(unix int64) string {
		if unix == 0 {
			return "never"
		}
		d := time.Since(time.Unix(unix, 0))
		switch {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return fmt.Sprintf("%dm ago", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%dh ago", int(d.Hours()))
		default:
			return fmt.Sprintf("%dd ago", int(d.Hours()/24))
		}
	},
	"nullago": func(v sql.NullInt64) string {
		if !v.Valid {
			return "never"
		}
		d := time.Since(time.Unix(v.Int64, 0))
		switch {
		case d < time.Hour:
			return fmt.Sprintf("%dm ago", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%dh ago", int(d.Hours()))
		default:
			return fmt.Sprintf("%dd ago", int(d.Hours()/24))
		}
	},
	"stamp": func(t time.Time) string { return t.Format("Mon 2 Jan 15:04") },
	"pct":   pctText,
	"inc":   func(i int) int { return i + 1 },
	"dec1":  dec1,
	"clock": func(t time.Time) string { return t.Format("Mon 15:04") },
	"date":  func(unix int64) string { return time.Unix(unix, 0).Format("2006-01-02 15:04") },
	"num": func(f float64) string {
		if f == math.Trunc(f) {
			return strconv.FormatFloat(f, 'f', 0, 64)
		}
		return strconv.FormatFloat(f, 'f', -1, 64)
	},
	"fetcherr": friendlyError,
	"short": func(s string, n int) string {
		if len(s) <= n {
			return s
		}
		return s[:n] + "…"
	},
}

// Page is passed to every template.
type Page struct {
	Title   string
	Nav     string
	Authed  bool
	Msg     string
	Err     string
	Version string
	Data    any
}

var okMessages = map[string]string{
	"saved": "Saved.", "deleted": "Deleted.", "imported": "Imported.", "revoked": "Session revoked.", "widget-revoked": "Widget token revoked.",
	"retry-ok": "Fetched: the source works again.", "retry-failed": "Still failing: see the source's status.",
	"retry-queued": "Retry scheduled: the source is fetched within a minute.",
	"recovered":    "Signed in with a recovery code. Add a new passkey now and consider regenerating codes.",
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, status int, p Page) {
	t, ok := s.pages[name]
	if !ok {
		http.Error(w, "no template "+name, 500)
		return
	}
	p.Authed = s.Auth.Authenticated(r)
	p.Version = s.Version
	if p.Msg == "" {
		p.Msg = okMessages[r.URL.Query().Get("ok")]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := t.ExecuteTemplate(w, "layout", p); err != nil {
		s.Log.Error("render", "page", name, "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("request failed", "path", r.URL.Path, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func (s *Server) settings() settings.Settings {
	st, err := settings.Load(s.DB)
	if err != nil {
		s.Log.Error("load settings", "err", err)
	}
	return st
}

// Handler returns the full HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		b, _ := fs.ReadFile(static, "manifest.webmanifest")
		w.Write(b)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.DB.Ping(); err != nil {
			http.Error(w, "db", 503)
			return
		}
		w.Write([]byte("ok\n"))
	})

	// Dashboard widget: its own read-only bearer token, no session.
	mux.HandleFunc("GET /api/widget", s.apiWidget)
	mux.HandleFunc("GET /api/health", s.apiHealth) // same token; 200 ok or 503 + reasons, for monitors

	// Public: login and enrollment.
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /auth/login/begin", s.loginBegin)
	mux.HandleFunc("POST /auth/login/finish", s.loginFinish)
	mux.HandleFunc("POST /login/recovery", s.loginRecovery)
	mux.HandleFunc("GET /enroll", s.enrollPage)
	mux.HandleFunc("POST /auth/register/begin", s.registerBegin)
	mux.HandleFunc("POST /auth/register/finish", s.registerFinish)

	// Owner only.
	priv := http.NewServeMux()
	priv.HandleFunc("GET /{$}", s.home)
	priv.HandleFunc("GET /e/{id}", s.editionPage)
	priv.HandleFunc("GET /editions", s.editionsPage)
	priv.HandleFunc("GET /go/{id}", s.open)
	priv.HandleFunc("POST /items/{id}/read", s.markRead)
	priv.HandleFunc("POST /items/{id}/unread", s.markUnread)
	priv.HandleFunc("POST /e/{id}/done", s.markEditionRead)
	priv.HandleFunc("POST /logout", s.logout)
	priv.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/sources", http.StatusSeeOther)
	})
	priv.HandleFunc("GET /admin/sources", s.adminSources)
	priv.HandleFunc("GET /admin/sources/{id}", s.adminSourceForm)
	priv.HandleFunc("GET /admin/sources/{id}/stats", s.adminSourceStats)
	priv.HandleFunc("GET /admin/stats", s.adminStats)
	priv.HandleFunc("GET /docs", s.docsPage)
	priv.HandleFunc("POST /admin/sources/{id}", s.adminSourceSave)
	priv.HandleFunc("POST /admin/sources/{id}/delete", s.adminSourceDelete)
	priv.HandleFunc("POST /admin/sources/{id}/retry", s.adminSourceRetry)
	priv.HandleFunc("GET /admin/rules", s.adminRules)
	priv.HandleFunc("POST /admin/rules", s.adminRuleAdd)
	priv.HandleFunc("POST /admin/rules/{id}/delete", s.adminRuleDelete)
	priv.HandleFunc("GET /admin/settings", s.adminSettings)
	priv.HandleFunc("POST /admin/settings", s.adminSettingsSave)
	priv.HandleFunc("GET /admin/export", s.adminExport)
	priv.HandleFunc("POST /admin/import", s.adminImport)
	priv.HandleFunc("GET /admin/security", s.adminSecurity)
	priv.HandleFunc("POST /admin/security/sessions/{hash}/revoke", s.adminRevokeSession)
	priv.HandleFunc("POST /admin/security/credentials/{id}/delete", s.adminDeleteCredential)
	priv.HandleFunc("POST /admin/security/recovery", s.adminNewRecoveryCodes)
	priv.HandleFunc("POST /admin/security/widget", s.adminNewWidgetToken)
	priv.HandleFunc("POST /admin/security/widget/revoke", s.adminRevokeWidgetToken)
	mux.Handle("/", s.requireAuth(priv))

	return s.securityHeaders(s.checkOrigin(mux))
}

func cacheStatic(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https: data:; script-src 'self'; "+
			"style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "same-origin") // nothing leaks to other sites; own forms keep a real Origin
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			hd.Set("Cache-Control", "no-store")
		}
		h.ServeHTTP(w, r)
	})
}

// sameOrigin reports whether a state-changing request comes from our own pages.
// Origin is checked first; some browsers send "Origin: null" for form posts
// (e.g. under strict referrer policies), so Sec-Fetch-Site, which pages on
// other sites cannot forge, is accepted as the fallback.
func (s *Server) sameOrigin(r *http.Request) bool {
	switch o := r.Header.Get("Origin"); o {
	case s.Auth.Origin:
		return true
	case "", "null":
		return r.Header.Get("Sec-Fetch-Site") == "same-origin"
	default:
		return false
	}
}

// checkOrigin rejects state-changing requests from other origins (CSRF).
func (s *Server) checkOrigin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.sameOrigin(r) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.Auth.Authenticated(r) {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			http.Error(w, "login required", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// back redirects to a same-site path from the form, or fallback.
func back(w http.ResponseWriter, r *http.Request, fallback string) {
	to := r.FormValue("back")
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.Contains(to, "\\") {
		to = fallback
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}
