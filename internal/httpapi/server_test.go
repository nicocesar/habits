package httpapi

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nicocesar/habits/internal/habit"
	"github.com/nicocesar/habits/internal/kv"
)

type client struct {
	t   *testing.T
	srv *httptest.Server
	hc  *http.Client
}

func newApp(t *testing.T) (*httptest.Server, *habit.Service) {
	b, err := kv.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := &habit.Service{Store: habit.NewStore(b), CalendarName: "Habits", Logf: t.Logf}
	s, err := New(Config{
		Service: svc, Assets: os.DirFS("../../cmd/server"),
		SessionSecret: "test-secret", TickToken: "tick", AdminToken: "admin",
		VAPIDPublic: "BPUB", Version: "0.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, svc
}

func newClient(t *testing.T, srv *httptest.Server) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, srv: srv, hc: &http.Client{Jar: jar}}
}

func (c *client) get(path string) (int, string) {
	c.t.Helper()
	resp, err := c.hc.Get(c.srv.URL + path)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (c *client) post(path string, form url.Values) (int, string) {
	c.t.Helper()
	req, _ := http.NewRequest("POST", c.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", c.srv.URL)
	resp, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func mustContain(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Fatalf("page lacks %q:\n%s", w, body)
		}
	}
}

func TestFlow(t *testing.T) {
	srv, svc := newApp(t)
	c := newClient(t, srv)

	code, body := c.get("/")
	if code != 200 {
		t.Fatalf("/ = %d", code)
	}
	mustContain(t, body, "One number a day", "v0.0.0 · dev")

	code, body = c.post("/signup", url.Values{"username": {"nico"}, "password": {"pa55word!"}, "password2": {"pa55word!"}, "tz": {"America/New_York"}})
	if code != 200 {
		t.Fatalf("signup = %d %s", code, body)
	}
	mustContain(t, body, "New habit", "Welcome")

	code, body = c.post("/habits", url.Values{
		"name": {"Beer"}, "unit": {"beers"}, "goal": {"max"}, "start": {"4"}, "from": {"2026-01-01"},
		"taper": {"on"}, "end": {"1"}, "to": {"2027-06-01"}, "reminder": {"on"}, "at": {"09:00"}, "yesterday": {"on"},
	})
	if code != 200 {
		t.Fatalf("create = %d %s", code, body)
	}
	mustContain(t, body, "Beer", "≤", "beers", "09:00", "data-push-banner")

	hs, _ := svc.Habits(t.Context(), mustUserID(t, svc, "nico"))
	if len(hs) != 1 {
		t.Fatalf("habits = %d", len(hs))
	}
	id := hs[0].ID
	if !hs[0].Reminder.Yesterday || hs[0].Plan.To != "2027-06-01" {
		t.Fatalf("saved %+v", hs[0])
	}

	// +1 twice → 2, with tally marks.
	today := habit.Today(mustUser(t, svc, "nico").Loc(), time.Now())
	for range 2 {
		if code, body = c.post("/habits/"+id+"/add", url.Values{"date": {today}, "delta": {"1"}}); code != 200 {
			t.Fatalf("add = %d %s", code, body)
		}
	}
	mustContain(t, body, `<span class="num">2</span>`, `class="tally"`)

	// The log page sets an exact value; the month page shows it.
	if code, body = c.post("/habits/"+id+"/log", url.Values{"date": {today}, "value": {"5"}, "next": {"/habits/" + id}}); code != 200 {
		t.Fatalf("log = %d %s", code, body)
	}
	mustContain(t, body, `class="missed`, "Streak")
	if code, _ = c.get("/habits/" + id + "/log?date=" + today); code != 200 {
		t.Fatalf("log page = %d", code)
	}
	if code, body = c.get("/habits/" + id + "/edit"); code != 200 {
		t.Fatal("edit page")
	}
	mustContain(t, body, `value="2027-06-01"`, `<option selected>09:00</option>`)
	if code, body = c.get("/settings"); code != 200 {
		t.Fatalf("settings = %d", code)
	}
	mustContain(t, body, "Turn on for this device", "no Google client configured")

	// A bad form comes back with its error and the typed values.
	code, body = c.post("/habits", url.Values{"name": {"Pages"}, "goal": {"min"}, "start": {"lots"}, "from": {today}})
	if code != 400 {
		t.Fatalf("bad form = %d", code)
	}
	mustContain(t, body, "should be a number", `value="Pages"`)

	// Someone else sees none of it.
	other := newClient(t, srv)
	other.post("/signup", url.Values{"username": {"eve"}, "password": {"pa55word!"}, "password2": {"pa55word!"}})
	for _, p := range []string{"/habits/" + id, "/habits/" + id + "/edit", "/habits/" + id + "/log"} {
		if code, _ := other.get(p); code != 404 {
			t.Fatalf("eve GET %s = %d", p, code)
		}
	}
	if code, _ := other.post("/habits/"+id+"/add", url.Values{"date": {today}, "delta": {"1"}}); code != 404 {
		t.Fatalf("eve add = %d", code)
	}
	if code, _ := other.get("/admin"); code != 404 {
		t.Fatalf("eve admin = %d", code)
	}

	// Cross-site posts are refused.
	req, _ := http.NewRequest("POST", srv.URL+"/habits/"+id+"/add", strings.NewReader("delta=1&date="+today))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	if resp, _ := c.hc.Do(req); resp.StatusCode != 403 {
		t.Fatalf("cross-site = %d", resp.StatusCode)
	}

	// Break-glass admin, then the admin page shows counts.
	req, _ = http.NewRequest("POST", srv.URL+"/admin/users/nico/admin", nil)
	req.Header.Set("Authorization", "Bearer admin")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 200 {
		t.Fatalf("make admin = %d", resp.StatusCode)
	}
	code, body = c.get("/admin")
	if code != 200 {
		t.Fatalf("admin = %d", code)
	}
	mustContain(t, body, "never run", "<dd>2</dd>")
	if strings.Contains(body, "Beer") || strings.Contains(body, ">eve<") {
		t.Fatal("admin page shows user data")
	}

	// Tick: token required, always 200 with it.
	req, _ = http.NewRequest("POST", srv.URL+"/tick", nil)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 401 {
		t.Fatalf("tick without token = %d", resp.StatusCode)
	}
	req.Header.Set("Authorization", "Bearer ")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 401 {
		t.Fatalf("tick with empty token = %d", resp.StatusCode)
	}
	req, _ = http.NewRequest("POST", srv.URL+"/tick", nil)
	req.Header.Set("Authorization", "Bearer tick")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 200 {
		t.Fatalf("tick = %d", resp.StatusCode)
	}

	// Log out everywhere kills the session.
	c.post("/settings/logout-everywhere", nil)
	if code, body = c.get("/settings"); !strings.Contains(body, "Log in") {
		t.Fatalf("still signed in after logout-everywhere: %d", code)
	}

	for _, p := range []string{"/sw.js", "/manifest.webmanifest", "/static/style.css", "/health", "/version"} {
		if code, _ := c.get(p); code != 200 {
			t.Fatalf("%s = %d", p, code)
		}
	}
}

func mustUser(t *testing.T, svc *habit.Service, name string) habit.User {
	claim, err := svc.Store.Usernames.Get(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	u, err := svc.User(t.Context(), claim.Value.UserID)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func mustUserID(t *testing.T, svc *habit.Service, name string) string {
	return mustUser(t, svc, name).ID
}
