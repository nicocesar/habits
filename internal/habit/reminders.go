package habit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nicocesar/habits/internal/kv"
	"github.com/nicocesar/habits/internal/webpush"
)

// nextSlot is the UTC quarter hour of the reminder's next firing: today at
// At if that is still ahead and today hasn't fired, else tomorrow at At.
// Recomputed after every firing, so daylight-saving changes move it.
func nextSlot(r Reminder, loc *time.Location, now time.Time) string {
	if !r.On {
		return ""
	}
	today := Today(loc, now)
	fire := fireTime(r, today, loc)
	if r.LastFired == today || !now.Before(fire) {
		fire = fireTime(r, AddDays(today, 1), loc)
	}
	return fire.UTC().Format("15:04")
}

// fireTime is the instant of date's reminder in loc.
func fireTime(r Reminder, date string, loc *time.Location) time.Time {
	t, err := time.ParseInLocation(DateFmt+" 15:04", date+" "+r.At, loc)
	if err != nil {
		return DayStart(date, loc)
	}
	return t
}

// SubKey is a subscription's key: a hash of its endpoint.
func SubKey(endpoint string) string {
	h := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(h[:12])
}

// Subscribe stores a browser's push subscription for u. A subscription
// another user had on this browser moves to u.
func (s *Service) Subscribe(ctx context.Context, u User, sub webpush.Subscription, label string) error {
	if sub.Endpoint == "" || sub.Keys.P256dh == "" || sub.Keys.Auth == "" || len(sub.Endpoint) > 1024 {
		return UserError("That isn't a push subscription.")
	}
	if len(label) > 80 {
		label = label[:80]
	}
	_, err := kv.Update(ctx, s.Store.Subs, SubKey(sub.Endpoint), func(e *kv.Entry[Subscription], exists bool) error {
		e.Value = Subscription{
			UserID: u.ID, Endpoint: sub.Endpoint, P256dh: sub.Keys.P256dh, Auth: sub.Keys.Auth,
			Label: label, Created: s.now().UTC(),
		}
		return nil
	})
	return err
}

// Unsubscribe forgets one of u's subscriptions.
func (s *Service) Unsubscribe(ctx context.Context, u User, key string) error {
	e, err := s.Store.Subs.Get(ctx, key)
	if errors.Is(err, kv.ErrNotFound) || (err == nil && e.Value.UserID != u.ID) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.Store.Subs.Delete(ctx, key, 0)
}

// SubEntry is a subscription with its key, for the settings page.
type SubEntry struct {
	Key string
	Subscription
}

// Subscriptions lists u's devices.
func (s *Service) Subscriptions(ctx context.Context, userID string) ([]SubEntry, error) {
	es, err := s.Store.Subs.List(ctx, kv.Query{Field: "UserID", Value: userID})
	if err != nil {
		return nil, err
	}
	out := make([]SubEntry, 0, len(es))
	for _, e := range es {
		out = append(out, SubEntry{e.Key, e.Value})
	}
	return out, nil
}

// Push is the payload the service worker shows (static/sw.js).
type Push struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag,omitempty"`  // a newer push with the same tag replaces the older one
	Test  string `json:"test,omitempty"` // set on test pushes: the target device's key, or "all"
}

// SendTest pushes a test message to every device of u.
func (s *Service) SendTest(ctx context.Context, u User) (sent int, err error) {
	if s.Push == nil {
		return 0, UserError("Reminders aren't set up on this server (no VAPID key).")
	}
	return s.pushUser(ctx, u.ID, testPush("all"))
}

// SendTestTo pushes a test message to one of u's devices.
func (s *Service) SendTestTo(ctx context.Context, u User, key string) (sent int, err error) {
	if s.Push == nil {
		return 0, UserError("Reminders aren't set up on this server (no VAPID key).")
	}
	return s.push(ctx, u.ID, key, testPush(key))
}

// testPush carries Test so the service worker can report its arrival to
// the open page: that tells "never delivered" from "delivered but the
// system hid it".
func testPush(key string) Push {
	return Push{Title: "Habits", Body: "Reminders work on this device.", URL: "/settings#reminders", Tag: "test", Test: key}
}

// pushUser sends p to all of userID's subscriptions, metering each and
// dropping the ones that are gone or keep failing.
func (s *Service) pushUser(ctx context.Context, userID string, p Push) (sent int, err error) {
	return s.push(ctx, userID, "", p)
}

// push sends p to userID's subscriptions, or only the one keyed only.
func (s *Service) push(ctx context.Context, userID, only string, p Push) (sent int, err error) {
	all, err := s.Store.Subs.List(ctx, kv.Query{Field: "UserID", Value: userID})
	if err != nil {
		return 0, err
	}
	var subs []kv.Entry[Subscription]
	for _, sub := range all {
		if only == "" || sub.Key == only {
			subs = append(subs, sub)
		}
	}
	if only != "" && len(subs) == 0 {
		return 0, UserError("That device isn't signed up for reminders.")
	}
	payload, _ := json.Marshal(p)
	var lastErr error
	for _, sub := range subs {
		ws := webpush.Subscription{Endpoint: sub.Value.Endpoint}
		ws.Keys.P256dh, ws.Keys.Auth = sub.Value.P256dh, sub.Value.Auth
		sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		perr := s.Push.Send(sctx, ws, webpush.Message{Payload: payload, TTL: 12 * time.Hour, Topic: topic(p.Tag)})
		cancel()
		if errors.Is(perr, webpush.ErrGone) {
			s.Store.Subs.Delete(ctx, sub.Key, 0)
			continue
		}
		drop := false
		kv.Update(ctx, s.Store.Subs, sub.Key, func(e *kv.Entry[Subscription], exists bool) error {
			if !exists {
				return kv.ErrSkip
			}
			if perr != nil {
				e.Value.Failed++
				e.Value.Strikes++
				e.Value.LastError = perr.Error()
				drop = e.Value.Strikes >= maxStrikes
			} else {
				e.Value.Sent++
				e.Value.Strikes = 0
				e.Value.LastError = ""
				e.Value.LastSent = s.now().UTC()
			}
			return nil
		})
		if drop {
			s.Store.Subs.Delete(ctx, sub.Key, 0)
		}
		if perr != nil {
			lastErr = perr
			continue
		}
		sent++
	}
	if sent == 0 && lastErr != nil {
		return 0, lastErr
	}
	return sent, nil
}

// topic turns a tag into a Topic header value (≤ 32 URL-safe chars).
func topic(tag string) string {
	if tag == "" {
		return ""
	}
	h := sha256.Sum256([]byte(tag))
	return hex.EncodeToString(h[:16])
}

// TickResult is the reminders' share of a /tick response.
type TickResult struct {
	Due     int      `json:"due"`
	Sent    int      `json:"sent"`
	Skipped int      `json:"skipped"` // already logged, or outside the firing hour
	Paused  int      `json:"paused"`  // users who got the "paused" notice
	Errors  []string `json:"errors,omitempty"`
}

const (
	tickBudget = 90 * time.Second
	tickMax    = 500
)

// Tick sends the reminders due in this quarter hour or the one before (a
// late Scheduler run still delivers). It never fails as a whole.
func (s *Service) Tick(ctx context.Context) TickResult {
	var res TickResult
	now := s.now()
	deadline := now.Add(tickBudget)
	q := now.UTC().Truncate(15 * time.Minute)
	users := map[string]*User{}
	pausedNow := map[string]bool{}
	for _, slot := range []string{q.Format("15:04"), q.Add(-15 * time.Minute).Format("15:04")} {
		hs, err := s.Store.Habits.List(ctx, kv.Query{Field: "Slot", Value: slot})
		if err != nil {
			res.Errors = append(res.Errors, "list "+slot+": "+err.Error())
			continue
		}
		for _, he := range hs {
			if res.Due >= tickMax || s.now().After(deadline) {
				res.Errors = append(res.Errors, "budget reached; the rest waits for the next tick")
				return res
			}
			res.Due++
			h := he.Value
			u, ok := users[h.UserID]
			if !ok {
				uu, err := s.User(ctx, h.UserID)
				if err != nil {
					res.Errors = append(res.Errors, fmt.Sprintf("user of %s: %v", h.ID, err))
					continue
				}
				u, users[h.UserID] = &uu, &uu
			}
			if err := s.fire(ctx, *u, h, now, &res, pausedNow); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("habit %s: %v", h.ID, err))
			}
		}
	}
	return res
}

// fire handles one due habit: claim today's firing (so two ticks never
// both send), then push unless the day is already logged.
func (s *Service) fire(ctx context.Context, u User, h Habit, now time.Time, res *TickResult, pausedNow map[string]bool) error {
	loc := u.Loc()
	today := Today(loc, now)
	at := fireTime(h.Reminder, today, loc)
	inHour := !now.Before(at) && now.Before(at.Add(time.Hour))
	idle := now.Sub(u.LastSeen) > IdleWindow

	claimed := false
	_, err := kv.Update(ctx, s.Store.Habits, h.ID, func(e *kv.Entry[Habit], exists bool) error {
		claimed = false
		if !exists || !e.Value.Reminder.On {
			return kv.ErrSkip
		}
		r := &e.Value.Reminder
		if r.LastFired != today && inHour {
			r.LastFired = today
			claimed = true
		}
		r.Slot = nextSlot(*r, loc, now)
		return nil
	})
	if err != nil {
		return err
	}
	if !claimed {
		res.Skipped++
		return nil
	}
	if idle {
		if !u.Paused && !pausedNow[u.ID] {
			pausedNow[u.ID] = true
			res.Paused++
			s.UpdateUser(ctx, u.ID, func(x *User) error { x.Paused = true; return nil })
			_, err := s.pushUser(ctx, u.ID, Push{
				Title: "Reminders paused",
				Body:  "You haven't opened Habits in a month, so reminders stopped. Open it to turn them back on.",
				URL:   "/", Tag: "paused",
			})
			return err
		}
		res.Skipped++
		return nil
	}
	day := today
	if h.Reminder.Yesterday {
		day = AddDays(today, -1)
	}
	if _, err := s.Store.Entries.Get(ctx, EntryKey(h.ID, day)); err == nil {
		res.Skipped++
		return nil
	} else if !errors.Is(err, kv.ErrNotFound) {
		return err
	}
	sent, err := s.pushUser(ctx, u.ID, reminderPush(h, day, today))
	res.Sent += sent
	return err
}

func reminderPush(h Habit, day, today string) Push {
	when := "today"
	if day != today {
		when = "yesterday"
	}
	unit := h.Unit
	if unit == "" {
		unit = "times"
	}
	body := fmt.Sprintf("How many %s %s?", unit, when)
	if h.Goal == Record {
		body = fmt.Sprintf("Time to record %s.", when)
	}
	if t, ok := h.Plan.Target(day); ok && h.HasTarget() {
		body += " Target: " + TargetText(h.Goal, t) + "."
	}
	return Push{Title: h.Name, Body: body, URL: "/habits/" + h.ID + "/log?date=" + day, Tag: "h-" + h.ID}
}

// LastTick is when /tick last ran and what it said, for the admin page.
func (s *Service) LastTick(ctx context.Context) (Meta, error) {
	e, err := s.Store.Meta.Get(ctx, "tick")
	if errors.Is(err, kv.ErrNotFound) {
		return Meta{}, nil
	}
	return e.Value, err
}

// RecordTick stores the last Tick's time and summary.
func (s *Service) RecordTick(ctx context.Context, summary string) {
	kv.Update(ctx, s.Store.Meta, "tick", func(e *kv.Entry[Meta], _ bool) error {
		e.Value = Meta{At: s.now().UTC(), Notes: summary}
		return nil
	})
}

// CountToday increments a per-day counter (sign-ups per address) and
// returns the new count.
func (s *Service) CountToday(ctx context.Context, name string) (int, error) {
	key := "count/" + s.now().UTC().Format(DateFmt) + "/" + name
	e, err := kv.Update(ctx, s.Store.Meta, key, func(e *kv.Entry[Meta], _ bool) error {
		e.Value.N++
		e.Value.At = s.now().UTC()
		return nil
	})
	return e.Value.N, err
}
