package habit

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nicocesar/gcalkit"
	"golang.org/x/crypto/bcrypt"

	"github.com/nicocesar/habits/internal/kv"
	"github.com/nicocesar/habits/internal/webpush"
)

// Service is the domain API the web layer calls. Every method that reads
// or changes a user's data takes that user and checks ownership.
type Service struct {
	Store Store
	Cal   *gcalkit.Client // nil: calendar sync is off (no Google client configured)
	Push  *webpush.Sender // nil: reminders are off (no VAPID key)
	// CalendarName is the Google calendar gcalkit creates per user.
	CalendarName string
	Now          func() time.Time
	Logf         func(format string, a ...any)
}

// Tunables.
const (
	// IdleWindow: reminders stop for a user not seen in this long (ADR 0005).
	IdleWindow = 30 * 24 * time.Hour
	// CalendarAhead is how many days ahead Targets appear in Google (ADR 0007).
	CalendarAhead = 14
	// calendarBack is how far back a Habit change rewrites its events.
	calendarBack = 60
	maxHabits    = 30
	maxStrikes   = 5
	minPassword  = 8
)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(format string, a ...any) {
	if s.Logf != nil {
		s.Logf(format, a...)
		return
	}
	log.Printf(format, a...)
}

// UserError is a problem the person can fix; its text is shown to them.
type UserError string

func (e UserError) Error() string { return string(e) }

func newID() string {
	b := make([]byte, 10)
	rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$`)

// ---- accounts ----------------------------------------------------------------

// SignUp creates an account (ADR 0002: open sign-up).
func (s *Service) SignUp(ctx context.Context, username, password, tz string) (User, error) {
	username = strings.TrimSpace(username)
	if !usernameRE.MatchString(username) {
		return User{}, UserError("Usernames are 2–32 letters, digits, dots, dashes or underscores.")
	}
	if utf8.RuneCountInString(password) < minPassword {
		return User{}, UserError(fmt.Sprintf("Use a password of at least %d characters.", minPassword))
	}
	if len(password) > 72 {
		return User{}, UserError("That password is too long (72 bytes at most).")
	}
	if _, err := time.LoadLocation(tz); err != nil || tz == "" || tz == "Local" {
		tz = "UTC"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	now := s.now().UTC()
	u := User{ID: newID(), Username: username, Hash: hash, TimeZone: tz, Created: now, LastSeen: now, CredVersion: 1}
	if _, err := s.Store.Usernames.Put(ctx, kv.Entry[UsernameClaim]{Key: NormUsername(username), Value: UsernameClaim{UserID: u.ID}}); err != nil {
		if errors.Is(err, kv.ErrConflict) {
			return User{}, UserError("That username is taken.")
		}
		return User{}, err
	}
	if _, err := s.Store.Users.Put(ctx, kv.Entry[User]{Key: u.ID, Value: u}); err != nil {
		s.Store.Usernames.Delete(ctx, NormUsername(username), 0)
		return User{}, err
	}
	return u, nil
}

// dummyHash makes a failed lookup cost as much as a wrong password.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("not a real password"), bcrypt.DefaultCost)

var errBadLogin = UserError("Wrong username or password.")

// Login checks a username and password.
func (s *Service) Login(ctx context.Context, username, password string) (User, error) {
	claim, err := s.Store.Usernames.Get(ctx, NormUsername(username))
	if err != nil {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		if errors.Is(err, kv.ErrNotFound) {
			return User{}, errBadLogin
		}
		return User{}, err
	}
	u, err := s.User(ctx, claim.Value.UserID)
	if err != nil {
		return User{}, err
	}
	if bcrypt.CompareHashAndPassword(u.Hash, []byte(password)) != nil {
		return User{}, errBadLogin
	}
	return u, nil
}

// User loads a user by ID.
func (s *Service) User(ctx context.Context, id string) (User, error) {
	e, err := s.Store.Users.Get(ctx, id)
	return e.Value, err
}

// Touch records a visit: at most one write an hour, plus whenever the
// visit un-pauses reminders or the origin changed.
func (s *Service) Touch(ctx context.Context, u User, origin string) {
	now := s.now().UTC()
	if now.Sub(u.LastSeen) < time.Hour && !u.Paused && (origin == "" || origin == u.Origin) {
		return
	}
	_, err := kv.Update(ctx, s.Store.Users, u.ID, func(e *kv.Entry[User], exists bool) error {
		if !exists {
			return kv.ErrSkip
		}
		e.Value.LastSeen, e.Value.Paused = now, false
		if origin != "" {
			e.Value.Origin = origin
		}
		return nil
	})
	if err != nil {
		s.logf("touch %s: %v", u.ID, err)
	}
}

// UpdateUser applies change to the stored user.
func (s *Service) UpdateUser(ctx context.Context, id string, change func(*User) error) (User, error) {
	e, err := kv.Update(ctx, s.Store.Users, id, func(e *kv.Entry[User], exists bool) error {
		if !exists {
			return kv.ErrNotFound
		}
		return change(&e.Value)
	})
	return e.Value, err
}

// ChangePassword checks the current password, sets the new one and logs
// every other browser out.
func (s *Service) ChangePassword(ctx context.Context, u User, current, next string) (User, error) {
	if bcrypt.CompareHashAndPassword(u.Hash, []byte(current)) != nil {
		return User{}, UserError("Your current password is wrong.")
	}
	if utf8.RuneCountInString(next) < minPassword || len(next) > 72 {
		return User{}, UserError(fmt.Sprintf("Use a new password of %d to 72 characters.", minPassword))
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	return s.UpdateUser(ctx, u.ID, func(x *User) error {
		x.Hash = hash
		x.CredVersion++
		return nil
	})
}

// SetTimeZone changes the user's zone and moves reminders and the
// calendar with it.
func (s *Service) SetTimeZone(ctx context.Context, u User, tz string) (User, error) {
	if _, err := time.LoadLocation(tz); err != nil || tz == "" || tz == "Local" {
		return User{}, UserError("That isn't a time zone name like America/New_York.")
	}
	u, err := s.UpdateUser(ctx, u.ID, func(x *User) error { x.TimeZone = tz; return nil })
	if err != nil {
		return User{}, err
	}
	hs, err := s.Habits(ctx, u.ID)
	if err != nil {
		return u, err
	}
	for _, h := range hs {
		if _, err := s.SaveHabit(ctx, u, h); err != nil {
			s.logf("retime %s: %v", h.ID, err)
		}
	}
	if s.Cal != nil {
		if b, err := s.Cal.Binding(ctx, u.Resource()); err == nil && b.Out != nil {
			b.TimeZone = tz
			if err := s.Cal.Bind(ctx, u.Resource(), b); err != nil {
				s.logf("rebind %s: %v", u.ID, err)
			}
		}
	}
	return u, nil
}

// DeleteAccount removes the user and everything they own, and cleans
// their Google calendar up.
func (s *Service) DeleteAccount(ctx context.Context, u User) error {
	if s.Cal != nil {
		if conns, err := s.Cal.Connections(ctx, u.ID); err == nil {
			for _, c := range conns {
				if err := s.Cal.Disconnect(ctx, c.ID); err != nil {
					s.logf("delete %s: disconnect: %v", u.ID, err)
				}
			}
		}
		if err := s.Cal.Unbind(ctx, u.Resource()); err != nil {
			s.logf("delete %s: unbind: %v", u.ID, err)
		}
	}
	hs, err := s.Habits(ctx, u.ID)
	if err != nil {
		return err
	}
	for _, h := range hs {
		if err := s.deleteHabitData(ctx, h); err != nil {
			return err
		}
	}
	subs, err := s.Store.Subs.List(ctx, kv.Query{Field: "UserID", Value: u.ID})
	if err != nil {
		return err
	}
	for _, sub := range subs {
		s.Store.Subs.Delete(ctx, sub.Key, 0)
	}
	s.Store.Usernames.Delete(ctx, NormUsername(u.Username), 0)
	return s.Store.Users.Delete(ctx, u.ID, 0)
}

// ---- habits ------------------------------------------------------------------

// Habits lists a user's habits, oldest first.
func (s *Service) Habits(ctx context.Context, userID string) ([]Habit, error) {
	es, err := s.Store.Habits.List(ctx, kv.Query{Field: "UserID", Value: userID})
	if err != nil {
		return nil, err
	}
	out := make([]Habit, 0, len(es))
	for _, e := range es {
		out = append(out, e.Value)
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].Created.Equal(out[b].Created) {
			return out[a].Created.Before(out[b].Created)
		}
		return out[a].ID < out[b].ID
	})
	return out, nil
}

// ErrNotFound is any record that is missing or not the caller's.
var ErrNotFound = kv.ErrNotFound

// Habit loads one of the user's habits; another user's is ErrNotFound.
func (s *Service) Habit(ctx context.Context, userID, id string) (Habit, error) {
	e, err := s.Store.Habits.Get(ctx, id)
	if err != nil {
		return Habit{}, err
	}
	if e.Value.UserID != userID {
		return Habit{}, ErrNotFound
	}
	return e.Value, nil
}

var atRE = regexp.MustCompile(`^([01][0-9]|2[0-3]):(00|15|30|45)$`)

// SaveHabit validates and stores h (new when h.ID is empty), then moves
// its reminder slot and calendar events to match.
func (s *Service) SaveHabit(ctx context.Context, u User, h Habit) (Habit, error) {
	h.Name = strings.TrimSpace(h.Name)
	h.Unit = strings.TrimSpace(h.Unit)
	switch {
	case h.Name == "" || utf8.RuneCountInString(h.Name) > 40:
		return Habit{}, UserError("Give the habit a name of up to 40 characters.")
	case utf8.RuneCountInString(h.Unit) > 20:
		return Habit{}, UserError("Keep the unit under 20 characters.")
	case h.Goal != AtMost && h.Goal != AtLeast && h.Goal != Record:
		return Habit{}, UserError("Pick a kind of target.")
	}
	if h.Goal == Record {
		h.Plan, h.Calendar = nil, false
	} else {
		if h.Plan == nil {
			return Habit{}, UserError("A target needs a number and a start date.")
		}
		if err := h.Plan.Validate(); err != nil {
			return Habit{}, UserError(err.Error())
		}
	}
	if h.Reminder.On && !atRE.MatchString(h.Reminder.At) {
		return Habit{}, UserError("Reminders go out on the quarter hour, like 21:00 or 08:15.")
	}
	var old *Habit
	if h.ID == "" {
		hs, err := s.Habits(ctx, u.ID)
		if err != nil {
			return Habit{}, err
		}
		if len(hs) >= maxHabits {
			return Habit{}, UserError(fmt.Sprintf("%d habits is the limit.", maxHabits))
		}
		h.ID, h.UserID, h.Created = newID(), u.ID, s.now().UTC()
	} else {
		prev, err := s.Habit(ctx, u.ID, h.ID)
		if err != nil {
			return Habit{}, err
		}
		old = &prev
		h.UserID, h.Created = prev.UserID, prev.Created
		h.Reminder.LastFired = prev.Reminder.LastFired
	}
	h.Reminder.Slot = nextSlot(h.Reminder, u.Loc(), s.now())
	_, err := kv.Update(ctx, s.Store.Habits, h.ID, func(e *kv.Entry[Habit], exists bool) error {
		if exists && e.Value.UserID != u.ID {
			return ErrNotFound
		}
		e.Value = h
		return nil
	})
	if err != nil {
		return Habit{}, err
	}
	s.syncHabit(ctx, u, old, &h)
	return h, nil
}

// DeleteHabit removes a habit, its entries and its calendar events.
func (s *Service) DeleteHabit(ctx context.Context, u User, id string) error {
	h, err := s.Habit(ctx, u.ID, id)
	if err != nil {
		return err
	}
	s.syncHabit(ctx, u, &h, nil)
	return s.deleteHabitData(ctx, h)
}

func (s *Service) deleteHabitData(ctx context.Context, h Habit) error {
	es, err := s.Store.Entries.List(ctx, kv.Query{Field: "HabitID", Value: h.ID})
	if err != nil {
		return err
	}
	for _, e := range es {
		if err := s.Store.Entries.Delete(ctx, e.Key, 0); err != nil {
			return err
		}
	}
	return s.Store.Habits.Delete(ctx, h.ID, 0)
}

// ---- entries -----------------------------------------------------------------

// Entries returns a habit's entries by date. The caller has already
// checked ownership by loading h through Habit.
func (s *Service) Entries(ctx context.Context, h Habit) (map[string]Entry, error) {
	es, err := s.Store.Entries.List(ctx, kv.Query{Field: "HabitID", Value: h.ID})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Entry, len(es))
	for _, e := range es {
		if e.Value.UserID == h.UserID {
			out[e.Value.Date] = e.Value
		}
	}
	return out, nil
}

// SetEntry records value for date (replacing any earlier value); clear
// removes the day's entry instead.
func (s *Service) SetEntry(ctx context.Context, u User, h Habit, date string, value float64, clear bool) error {
	if _, err := time.Parse(DateFmt, date); err != nil {
		return UserError("That isn't a date.")
	}
	if date > AddDays(Today(u.Loc(), s.now()), 1) {
		return UserError("That day hasn't happened yet.")
	}
	if value < 0 || value > 1e6 {
		return UserError("Use a number between 0 and 1,000,000.")
	}
	key := EntryKey(h.ID, date)
	if clear {
		if err := s.Store.Entries.Delete(ctx, key, 0); err != nil {
			return err
		}
	} else {
		_, err := kv.Update(ctx, s.Store.Entries, key, func(e *kv.Entry[Entry], exists bool) error {
			e.Value = Entry{HabitID: h.ID, UserID: u.ID, Date: date, Value: Round(value), Updated: s.now().UTC()}
			return nil
		})
		if err != nil {
			return err
		}
	}
	s.syncDays(ctx, u, &h, []string{date})
	return nil
}

// AddToEntry adds delta to the day's value (the +1 button), never below 0.
func (s *Service) AddToEntry(ctx context.Context, u User, h Habit, date string, delta float64) error {
	cur := 0.0
	if e, err := s.Store.Entries.Get(ctx, EntryKey(h.ID, date)); err == nil && e.Value.UserID == u.ID {
		cur = e.Value.Value
	}
	return s.SetEntry(ctx, u, h, date, max(cur+delta, 0), false)
}

// ---- stats -------------------------------------------------------------------

// Day is one date of a habit, ready to show.
type Day struct {
	Date      string
	Value     float64
	Logged    bool
	Target    float64
	HasTarget bool
	Met       bool // logged and meeting the target
}

// DayOf describes date for h from its entries.
func DayOf(h Habit, entries map[string]Entry, date string) Day {
	d := Day{Date: date}
	if e, ok := entries[date]; ok {
		d.Value, d.Logged = e.Value, true
	}
	if h.HasTarget() {
		d.Target, d.HasTarget = h.Plan.Target(date)
	}
	d.Met = d.Logged && (!d.HasTarget || Met(h.Goal, d.Value, d.Target))
	return d
}

// Streak counts consecutive logged days meeting the target, ending
// yesterday or today (today counts only once it is met).
func Streak(h Habit, entries map[string]Entry, today string) int {
	n := 0
	d := today
	if !DayOf(h, entries, d).Met {
		d = AddDays(d, -1)
	}
	for range 3660 {
		if !DayOf(h, entries, d).Met {
			break
		}
		n++
		d = AddDays(d, -1)
	}
	return n
}
