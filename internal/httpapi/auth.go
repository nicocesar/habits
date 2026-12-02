package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nicocesar/habits/internal/habit"
)

const (
	cookieName  = "habits_session"
	sessionLife = 90 * 24 * time.Hour
)

type ctxKey struct{}

func (s *Server) sign(v string) string {
	m := hmac.New(sha256.New, []byte(s.cfg.SessionSecret))
	m.Write([]byte(v))
	return hex.EncodeToString(m.Sum(nil))
}

// setSession issues the signed cookie "uid.cv.exp.mac" (identity.md).
func (s *Server) setSession(w http.ResponseWriter, r *http.Request, u habit.User) {
	exp := strconv.FormatInt(time.Now().Add(sessionLife).Unix(), 10)
	v := u.ID + "." + strconv.Itoa(u.CredVersion) + "." + exp
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: v + "." + s.sign("session|"+v), Path: "/",
		MaxAge: int(sessionLife.Seconds()), HttpOnly: true,
		Secure:   strings.HasPrefix(origin(r), "https:"),
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// user resolves the session cookie, once per request. A bumped
// CredVersion (password change, "log out everywhere") rejects it.
func (s *Server) user(r *http.Request) (habit.User, bool) {
	if u, ok := r.Context().Value(ctxKey{}).(*habit.User); ok {
		return *u, u.ID != ""
	}
	return s.lookup(r)
}

func (s *Server) lookup(r *http.Request) (habit.User, bool) {
	if s.cfg.SessionSecret == "" {
		return habit.User{}, false
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return habit.User{}, false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 {
		return habit.User{}, false
	}
	v := strings.Join(parts[:3], ".")
	if !hmac.Equal([]byte(parts[3]), []byte(s.sign("session|"+v))) {
		return habit.User{}, false
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || time.Now().Unix() >= exp {
		return habit.User{}, false
	}
	u, err := s.svc.User(r.Context(), parts[0])
	if err != nil || strconv.Itoa(u.CredVersion) != parts[1] {
		return habit.User{}, false
	}
	return u, true
}

func withUser(r *http.Request, u habit.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxKey{}, &u))
}

// sameOrigin is the CSRF check for cookie-authenticated writes.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		o = r.Header.Get("Referer")
	}
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// page admits a signed-in user's page view; others go to /login.
func (s *Server) page(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.lookup(r)
		if !ok {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		s.svc.Touch(r.Context(), u, origin(r))
		h(w, withUser(r, u))
	}
}

// write admits a signed-in user's same-origin POST.
func (s *Server) write(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			http.Error(w, "Cross-site request refused.", http.StatusForbidden)
			return
		}
		u, ok := s.lookup(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		h(w, withUser(r, u))
	}
}

// adminPage admits a signed-in admin.
func (s *Server) adminPage(h http.HandlerFunc) http.HandlerFunc {
	return s.page(func(w http.ResponseWriter, r *http.Request) {
		if u, _ := s.user(r); !u.Admin {
			s.notFound(w, r)
			return
		}
		h(w, r)
	})
}

// bearer admits a request carrying want; an unset want admits nobody
// (rule 22: an empty Bearer is never valid).
func bearer(r *http.Request, want string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return want != "" && ok && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *Server) tick(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !bearer(r, s.cfg.TickToken) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

// clientIP is the first X-Forwarded-For hop (Cloud Run's front end sets
// it) or the socket peer.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		ip, _, _ := strings.Cut(xff, ",")
		return strings.TrimSpace(ip)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- sign-up, login, logout --------------------------------------------------

type authView struct {
	Error, Username, Next string
	Closed                bool
}

func (s *Server) handleSignupPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.lookup(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, "signup", http.StatusOK, authView{Closed: s.cfg.SignupsClosed})
}

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	v := authView{Username: r.FormValue("username"), Closed: s.cfg.SignupsClosed}
	if s.cfg.SignupsClosed {
		s.render(w, r, "signup", http.StatusForbidden, v)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "Cross-site request refused.", http.StatusForbidden)
		return
	}
	if s.cfg.SessionSecret == "" {
		v.Error = "This server has no SESSION_SECRET, so nobody can sign in."
		s.render(w, r, "signup", http.StatusServiceUnavailable, v)
		return
	}
	if r.FormValue("password") != r.FormValue("password2") {
		v.Error = "The two passwords don't match."
		s.render(w, r, "signup", http.StatusBadRequest, v)
		return
	}
	// Open sign-up has a per-address daily cap (ADR 0002). The address is
	// stored only as a keyed hash.
	n, err := s.svc.CountToday(r.Context(), "signup/"+s.sign("ip|" + clientIP(r))[:16])
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if n > s.cfg.SignupsPerIP {
		v.Error = "Too many accounts from this address today. Try again tomorrow."
		s.render(w, r, "signup", http.StatusTooManyRequests, v)
		return
	}
	u, err := s.svc.SignUp(r.Context(), r.FormValue("username"), r.FormValue("password"), r.FormValue("tz"))
	var ue habit.UserError
	if errors.As(err, &ue) {
		v.Error = ue.Error()
		s.render(w, r, "signup", http.StatusBadRequest, v)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setSession(w, r, u)
	http.Redirect(w, r, "/habits/new?welcome=1", http.StatusSeeOther)
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.lookup(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, "login", http.StatusOK, authView{Next: safeNext(r.FormValue("next"))})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	v := authView{Username: r.FormValue("username"), Next: safeNext(r.FormValue("next"))}
	if !sameOrigin(r) {
		http.Error(w, "Cross-site request refused.", http.StatusForbidden)
		return
	}
	if s.cfg.SessionSecret == "" {
		v.Error = "This server has no SESSION_SECRET, so nobody can sign in."
		s.render(w, r, "login", http.StatusServiceUnavailable, v)
		return
	}
	u, err := s.svc.Login(r.Context(), r.FormValue("username"), r.FormValue("password"))
	var ue habit.UserError
	if errors.As(err, &ue) {
		time.Sleep(300 * time.Millisecond)
		v.Error = ue.Error()
		s.render(w, r, "login", http.StatusUnauthorized, v)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setSession(w, r, u)
	s.svc.Touch(r.Context(), u, origin(r))
	http.Redirect(w, r, v.Next, http.StatusSeeOther)
}

// safeNext keeps a post-login redirect on this site.
func safeNext(n string) string {
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") || strings.HasPrefix(n, "/\\") {
		return "/"
	}
	return n
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	clearSession(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogoutEverywhere(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if _, err := s.svc.UpdateUser(r.Context(), u.ID, func(x *habit.User) error { x.CredVersion++; return nil }); err != nil {
		s.serverError(w, r, err)
		return
	}
	clearSession(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// handleMakeAdmin is the break-glass route (identity.md): ADMIN_TOKEN
// makes a user an admin, so the first admin can exist.
func (s *Server) handleMakeAdmin(w http.ResponseWriter, r *http.Request) {
	if !bearer(r, s.cfg.AdminToken) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	claim, err := s.svc.Store.Usernames.Get(r.Context(), habit.NormUsername(r.PathValue("username")))
	if err != nil {
		http.Error(w, "no such user", http.StatusNotFound)
		return
	}
	if _, err := s.svc.UpdateUser(r.Context(), claim.Value.UserID, func(x *habit.User) error { x.Admin = true; return nil }); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Write([]byte("ok\n"))
}

// CurrentUserID is gcalkit's CurrentUser: the signed-in user's ID.
func (s *Server) CurrentUserID(r *http.Request) (string, bool) {
	u, ok := s.lookup(r)
	return u.ID, ok
}
