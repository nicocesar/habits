// Package httpapi is the web layer. Every route declares which credential
// admits it (rule 21, identity.md):
//
//	public       GET /, /signup, /login, /static/…, /sw.js, /manifest.webmanifest,
//	             /healthz, /health, /version; POST /signup, /login
//	session      everything under /habits, /settings, /push, /calendar, /account;
//	             POST /logout. Writes also pass the Origin check (CSRF).
//	session+admin GET /admin
//	ADMIN_TOKEN  POST /admin/users/{username}/admin (break-glass: the first admin)
//	TICK_TOKEN   POST /tick; POST /gcal/work (checked by gcalkit)
//	gcalkit      GET /gcal/connect (session, via CurrentUser), /gcal/callback
//	             (signed OAuth state), POST /gcal/notify (per-channel token)
//
// Privacy (ADR 0003): a page shows only the signed-in user's own records;
// the admin page shows counts, never anyone's habits or entries.
package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/nicocesar/gcalkit"

	"github.com/nicocesar/habits/internal/habit"
)

// Config is everything the server needs; main fills it from env.
type Config struct {
	Service       *habit.Service
	Cal           *gcalkit.Client // nil: no Google client configured
	Assets        fs.FS           // cmd/server's embedded templates/ and static/
	SessionSecret string
	TickToken     string
	AdminToken    string
	VAPIDPublic   string // empty: reminders are off
	SignupsClosed bool
	SignupsPerIP  int    // per address per day; 0: 5
	SiteName      string // "Habits"
	Version       string
	Commit        string
	CommittedAt   string // RFC 3339 UTC
}

// Server is the HTTP handler.
type Server struct {
	cfg    Config
	svc    *habit.Service
	mux    *http.ServeMux
	assetv string
	stamp  string
	pages  map[string]*template.Template
}

var pageNames = []string{
	"home", "signup", "login", "today", "habit", "habit_form", "log",
	"settings", "admin", "notfound",
}

// staticHashed lists the CSS and JS whose content busts caches
// (web-layout.md): a new CSS/JS file must be added here.
var staticHashed = []string{"static/style.css", "static/push.js", "static/sw.js", "static/tz.js"}

// New parses every template up front: a broken one fails boot.
func New(cfg Config) (*Server, error) {
	if cfg.SiteName == "" {
		cfg.SiteName = "Habits"
	}
	if cfg.SignupsPerIP == 0 {
		cfg.SignupsPerIP = 5
	}
	s := &Server{cfg: cfg, svc: cfg.Service, mux: http.NewServeMux(), pages: map[string]*template.Template{}}
	h := sha256.New()
	for _, f := range staticHashed {
		b, err := fs.ReadFile(cfg.Assets, f)
		if err != nil {
			return nil, err
		}
		h.Write(b)
	}
	s.assetv = hex.EncodeToString(h.Sum(nil))[:10]
	s.stamp = buildStamp(cfg)
	funcs := template.FuncMap{
		"assetv": func() string { return s.assetv },
		"site":   func() string { return s.cfg.SiteName },
	}
	for _, name := range pageNames {
		t, err := template.New("").Funcs(funcs).ParseFS(cfg.Assets,
			"templates/layout.html", "templates/"+name+".html", "templates/fragments/*.html")
		if err != nil {
			return nil, err
		}
		s.pages[name] = t
	}
	s.routes()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	m := s.mux
	static, _ := fs.Sub(s.cfg.Assets, "static")
	files := http.FileServerFS(static)
	m.Handle("GET /static/", http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		files.ServeHTTP(w, r)
	})))
	// The service worker must be served from the root to control the
	// whole site, and must not be cached long or updates stall.
	m.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		b, _ := fs.ReadFile(s.cfg.Assets, "static/sw.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b)
	})
	m.HandleFunc("GET /manifest.webmanifest", s.handleManifest)

	// /healthz is the stack's name, but Cloud Run's front end answers
	// paths ending in "z" itself, so from outside the check is /health.
	health := func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) }
	m.HandleFunc("GET /healthz", health)
	m.HandleFunc("GET /health", health)
	m.HandleFunc("GET /version", s.handleVersion)

	m.HandleFunc("GET /{$}", s.handleHome)
	m.HandleFunc("GET /signup", s.handleSignupPage)
	m.HandleFunc("POST /signup", s.handleSignup)
	m.HandleFunc("GET /login", s.handleLoginPage)
	m.HandleFunc("POST /login", s.handleLogin)
	m.HandleFunc("POST /logout", s.write(s.handleLogout))

	m.HandleFunc("GET /habits/new", s.page(s.handleNewHabit))
	m.HandleFunc("POST /habits", s.write(s.handleCreateHabit))
	m.HandleFunc("GET /habits/{id}", s.page(s.handleHabit))
	m.HandleFunc("GET /habits/{id}/edit", s.page(s.handleEditHabit))
	m.HandleFunc("POST /habits/{id}", s.write(s.handleUpdateHabit))
	m.HandleFunc("POST /habits/{id}/delete", s.write(s.handleDeleteHabit))
	m.HandleFunc("POST /habits/{id}/add", s.write(s.handleAdd))
	m.HandleFunc("GET /habits/{id}/log", s.page(s.handleLogPage))
	m.HandleFunc("POST /habits/{id}/log", s.write(s.handleLog))

	m.HandleFunc("GET /settings", s.page(s.handleSettings))
	m.HandleFunc("POST /settings/timezone", s.write(s.handleTimeZone))
	m.HandleFunc("POST /settings/password", s.write(s.handlePassword))
	m.HandleFunc("POST /settings/logout-everywhere", s.write(s.handleLogoutEverywhere))
	m.HandleFunc("POST /account/delete", s.write(s.handleDeleteAccount))
	m.HandleFunc("POST /push/subscribe", s.write(s.handleSubscribe))
	m.HandleFunc("POST /push/{key}/delete", s.write(s.handleUnsubscribe))
	m.HandleFunc("POST /push/test", s.write(s.handlePushTest))
	m.HandleFunc("POST /push/{key}/test", s.write(s.handlePushTestOne))
	m.HandleFunc("GET /calendar/connected", s.page(s.handleCalendarConnected))
	m.HandleFunc("POST /calendar/disconnect", s.write(s.handleCalendarDisconnect))
	m.HandleFunc("POST /calendar/add-all", s.write(s.handleCalendarAddAll))

	m.HandleFunc("GET /admin", s.adminPage(s.handleAdmin))
	m.HandleFunc("POST /admin/users/{username}/admin", s.handleMakeAdmin)

	m.HandleFunc("POST /tick", s.tick(s.handleTick))
	if s.cfg.Cal != nil {
		m.Handle("/gcal/", s.cfg.Cal.Handler())
	}

	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.notFound(w, r) })
}

type pageView struct {
	Nav  navView
	Page any
}

type navView struct {
	Site     string
	Stamp    string
	Username string
	Admin    bool
	Here     string
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, status int, data any) {
	nav := navView{Site: s.cfg.SiteName, Stamp: s.stamp, Here: r.URL.Path}
	if u, ok := s.user(r); ok {
		nav.Username, nav.Admin = u.Username, u.Admin
	}
	var buf bytes.Buffer
	if err := s.pages[name].ExecuteTemplate(&buf, "layout", pageView{Nav: nav, Page: data}); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "Something broke while drawing this page.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "notfound", http.StatusNotFound, nil)
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	http.Error(w, "Something went wrong on our side. Try again in a moment.", http.StatusInternalServerError)
}

// buildStamp is the footer's "v0.1.0 · 1d0392a · 2026-11-27 21:40 UTC"
// (rule 19), leaving out what a local build doesn't know.
func buildStamp(cfg Config) string {
	var parts []string
	if cfg.Version != "" {
		parts = append(parts, "v"+cfg.Version)
	}
	if cfg.Commit != "" {
		parts = append(parts, cfg.Commit)
	} else {
		parts = append(parts, "dev")
	}
	if t, err := time.Parse(time.RFC3339, cfg.CommittedAt); err == nil {
		parts = append(parts, t.UTC().Format("2006-01-02 15:04 UTC"))
	}
	return strings.Join(parts, " · ")
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	c := s.cfg.Commit
	if c == "" {
		c = "dev"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(c + "\n"))
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	name := template.JSEscapeString(s.cfg.SiteName)
	w.Write([]byte(`{
  "name": "` + name + `",
  "short_name": "` + name + `",
  "start_url": "/",
  "scope": "/",
  "display": "standalone",
  "background_color": "#f4efe4",
  "theme_color": "#f4efe4",
  "icons": [
    {"src": "/static/icon-192.png", "sizes": "192x192", "type": "image/png"},
    {"src": "/static/icon-512.png", "sizes": "512x512", "type": "image/png"},
    {"src": "/static/icon.svg", "sizes": "any", "type": "image/svg+xml"}
  ]
}
`))
}

// origin is scheme://host of the request (rule 17).
func origin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
