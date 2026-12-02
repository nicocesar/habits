package habit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nicocesar/gcalkit"
	"github.com/nicocesar/gcalkit/gcalkittest"

	"github.com/nicocesar/habits/internal/kv"
	"github.com/nicocesar/habits/internal/webpush"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time)     { c.mu.Lock(); c.t = t; c.mu.Unlock() }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }
func newService(t *testing.T) *Service {
	b, err := kv.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Store: NewStore(b), CalendarName: "Habits", Logf: t.Logf}
}

// pushServer is a push service that records what it receives.
type pushServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits int
}

func newPush(t *testing.T, s *Service) *pushServer {
	ps := &pushServer{}
	ps.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.mu.Lock()
		ps.hits++
		ps.mu.Unlock()
		w.WriteHeader(201)
	}))
	t.Cleanup(ps.Close)
	_, keys, err := webpush.GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	s.Push = &webpush.Sender{Keys: keys, Subject: "mailto:t@example.com", HTTP: ps.Client()}
	return ps
}

func (p *pushServer) Hits() int { p.mu.Lock(); defer p.mu.Unlock(); return p.hits }

func testSub(endpoint string) webpush.Subscription {
	var s webpush.Subscription
	s.Endpoint = endpoint
	// A valid P-256 point and 16-byte auth from RFC 8291's example.
	s.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	s.Keys.Auth = "BTBZMqHH6r4Tts7J_aSIgg"
	return s
}

func TestReminders(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	ps := newPush(t, s)
	ny, _ := time.LoadLocation("America/New_York")
	clk := &clock{t: time.Date(2026, 12, 2, 12, 0, 0, 0, ny)}
	s.Now = clk.Now

	u, err := s.SignUp(ctx, "nico", "correct horse", "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignUp(ctx, "NICO", "another one", "UTC"); err == nil {
		t.Fatal("duplicate username accepted")
	}
	if err := s.Subscribe(ctx, u, testSub(ps.URL+"/p/1"), "test"); err != nil {
		t.Fatal(err)
	}
	h, err := s.SaveHabit(ctx, u, Habit{
		Name: "Beer", Unit: "beers", Goal: AtMost,
		Plan:     &Plan{From: "2026-12-01", Start: 3},
		Reminder: Reminder{On: true, At: "21:00"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.Reminder.Slot != "02:00" { // 21:00 EST
		t.Fatalf("slot = %q", h.Reminder.Slot)
	}

	// Not due at noon.
	if r := s.Tick(ctx); r.Due != 0 {
		t.Fatalf("noon tick: %+v", r)
	}
	// 21:07 local: the 21:00 slot is "the one before" a 21:15 truncation? No:
	// 21:07 truncates to 21:00, the current slot.
	clk.Set(time.Date(2026, 12, 2, 21, 7, 0, 0, ny))
	if r := s.Tick(ctx); r.Sent != 1 || len(r.Errors) > 0 {
		t.Fatalf("first tick: %+v", r)
	}
	if ps.Hits() != 1 {
		t.Fatalf("push hits = %d", ps.Hits())
	}
	if n, err := s.SendTestTo(ctx, u, SubKey(ps.URL+"/p/1")); n != 1 || err != nil {
		t.Fatalf("SendTestTo = %d, %v", n, err)
	}
	if _, err := s.SendTestTo(ctx, u, "nope"); err == nil {
		t.Fatal("SendTestTo an unknown device")
	}
	// A late second tick for the same slot sends nothing.
	clk.Set(time.Date(2026, 12, 2, 21, 16, 0, 0, ny))
	if r := s.Tick(ctx); r.Sent != 0 {
		t.Fatalf("second tick: %+v", r)
	}

	// Next day, already logged: no push.
	if err := s.SetEntry(ctx, u, h, "2026-12-03", 2, false); err != nil {
		t.Fatal(err)
	}
	clk.Set(time.Date(2026, 12, 3, 21, 0, 30, 0, ny))
	if r := s.Tick(ctx); r.Sent != 0 || r.Skipped != 1 {
		t.Fatalf("logged day: %+v", r)
	}

	// A month idle: one "paused" notice, then silence.
	s.UpdateUser(ctx, u.ID, func(x *User) error { x.LastSeen = clk.Now().AddDate(0, 0, -40); return nil })
	clk.Set(time.Date(2026, 12, 4, 21, 1, 0, 0, ny))
	if r := s.Tick(ctx); r.Paused != 1 || r.Sent != 0 {
		t.Fatalf("idle tick: %+v", r)
	}
	clk.Set(time.Date(2026, 12, 5, 21, 1, 0, 0, ny))
	if r := s.Tick(ctx); r.Paused != 0 || r.Sent != 0 {
		t.Fatalf("idle tick 2: %+v", r)
	}
	if ps.Hits() != 3 {
		t.Fatalf("push hits = %d, want 3", ps.Hits())
	}
	// A visit resumes them.
	u, _ = s.User(ctx, u.ID)
	s.Touch(ctx, u, "")
	clk.Set(time.Date(2026, 12, 6, 21, 1, 0, 0, ny))
	if r := s.Tick(ctx); r.Sent != 1 {
		t.Fatalf("resumed tick: %+v", r)
	}
}

func TestReminderAsksAboutYesterday(t *testing.T) {
	h := Habit{ID: "x", Name: "Beer", Unit: "beers", Goal: AtMost, Plan: &Plan{From: "2026-01-01", Start: 2},
		Reminder: Reminder{On: true, At: "09:00", Yesterday: true}}
	p := reminderPush(h, "2026-12-01", "2026-12-02")
	if !strings.Contains(p.Body, "yesterday") || !strings.Contains(p.Body, "≤ 2") || !strings.HasSuffix(p.URL, "date=2026-12-01") {
		t.Fatalf("%+v", p)
	}
}

func TestPrivacy(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	a, _ := s.SignUp(ctx, "alice", "password-a", "UTC")
	b, _ := s.SignUp(ctx, "bob", "password-b", "UTC")
	h, err := s.SaveHabit(ctx, a, Habit{Name: "Run", Goal: Record})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Habit(ctx, b.ID, h.ID); err != ErrNotFound {
		t.Fatalf("bob read alice's habit: %v", err)
	}
	h.Name = "hijack"
	if _, err := s.SaveHabit(ctx, b, h); err == nil {
		t.Fatal("bob overwrote alice's habit")
	}
	if err := s.DeleteHabit(ctx, b, h.ID); err == nil {
		t.Fatal("bob deleted alice's habit")
	}
	if hs, _ := s.Habits(ctx, b.ID); len(hs) != 0 {
		t.Fatalf("bob sees %d habits", len(hs))
	}
	if _, err := s.Login(ctx, "Alice", "password-a"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := s.Login(ctx, "alice", "password-b"); err == nil {
		t.Fatal("wrong password accepted")
	}
}

func TestCalendarSync(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	g := gcalkittest.NewFakeGoogle()
	defer g.Close()
	g.AddAccount("nico@example.com", "America/New_York")

	u, err := s.SignUp(ctx, "nico", "correct horse", "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	cal, err := gcalkit.New(gcalkit.Config{
		ClientID: gcalkittest.FakeClientID, ClientSecret: gcalkittest.FakeClientSecret,
		Endpoints:   g.Endpoints(),
		TokenKey:    "test:" + base64.StdEncoding.EncodeToString(make([]byte, 32)),
		Store:       kv.GCalStore(mustFS(t)),
		Source:      s,
		CurrentUser: func(*http.Request) (string, bool) { return u.ID, true },
		Logf:        t.Logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cal.WaitIdle()
	s.Cal = cal
	mux := http.NewServeMux()
	mux.Handle("/gcal/", cal.Handler())
	app := gcalkittest.AppServer(t, mux)
	g.Connect(t, app, func(*http.Request) {}, "nico@example.com")

	today := Today(u.Loc(), time.Now())
	h, err := s.SaveHabit(ctx, u, Habit{
		// Created with the calendar off: connecting turns it on.
		Name: "Beer", Unit: "beers", Goal: AtMost, Calendar: false,
		Plan: &Plan{From: AddDays(today, -3), To: AddDays(today, 25), Start: 4, End: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConnectCalendar(ctx, u); err != nil {
		t.Fatal(err)
	}
	if h, _ = s.Habit(ctx, u.ID, h.ID); !h.Calendar {
		t.Fatal("connecting didn't put the habit in the calendar")
	}
	g.Drain(t, cal)
	events := func() []gcalkittest.FakeEvent {
		c := g.Account("nico@example.com").CalendarNamed("Habits")
		if c == nil {
			t.Fatal("no Habits calendar")
		}
		return c.Events()
	}
	if n := len(events()); n != 3+1+CalendarAhead {
		t.Fatalf("events = %d, want %d", n, 3+1+CalendarAhead)
	}

	if err := s.SetEntry(ctx, u, h, today, 1, false); err != nil {
		t.Fatal(err)
	}
	g.Drain(t, cal)
	found := false
	for _, ev := range events() {
		if strings.HasPrefix(ev.Summary, "Beer 1 / ≤") {
			found = true
			if ev.Color != gcalkit.Basil || !ev.AllDay {
				t.Fatalf("logged event: %+v", ev)
			}
		}
	}
	if !found {
		t.Fatalf("no logged event among %+v", events())
	}

	// Turning the calendar off clears its events.
	h.Calendar = false
	if _, err := s.SaveHabit(ctx, u, h); err != nil {
		t.Fatal(err)
	}
	g.Drain(t, cal)
	if n := len(events()); n != 0 {
		b, _ := json.Marshal(events())
		t.Fatalf("after turning off: %d events: %s", n, b)
	}
}

func mustFS(t *testing.T) *kv.FS {
	b, err := kv.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return b
}
