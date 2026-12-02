// Package habit is the domain: Users, their Habits, the daily Entries,
// Targets planned over dates, Reminders sent by Web Push and the Google
// Calendar Items gcalkit mirrors. Vocabulary: CONTEXT.md.
//
// Privacy (ADR 0003): every Habit, Entry and Subscription carries its
// owner's UserID, and every read through Service takes the owner's ID and
// checks it. Nothing here lists another user's data for display.
package habit

import (
	"strings"
	"time"

	"github.com/nicocesar/gcalkit"

	"github.com/nicocesar/habits/internal/kv"
)

// User is one account.
type User struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"` // as typed; uniqueness is on its lowercase
	Hash        []byte    `json:"hash"`     // bcrypt
	TimeZone    string    `json:"tz"`       // IANA
	Admin       bool      `json:"admin,omitempty"`
	CredVersion int       `json:"cv"` // stamped into sessions; bumping it logs every browser out
	Created     time.Time `json:"created"`
	LastSeen    time.Time `json:"lastSeen"`
	// Paused is set when reminders stopped for inactivity and the one
	// "paused" notice went out (ADR 0005); any visit clears it.
	Paused bool `json:"paused,omitempty"`
	// Origin is the scheme://host the user last used, for links in
	// calendar events (gcalkit's Source runs without a request).
	Origin string `json:"origin,omitempty"`
}

func (User) Index() map[string]string { return map[string]string{} }

// Loc is the user's time zone, UTC if it can't be loaded.
func (u User) Loc() *time.Location {
	if l, err := time.LoadLocation(u.TimeZone); err == nil && u.TimeZone != "" {
		return l
	}
	return time.UTC
}

// Resource is the user's gcalkit Resource.
func (u User) Resource() gcalkit.ResourceID { return gcalkit.ResourceID("user:" + u.ID) }

// UsernameClaim reserves a lowercase username for a user. Created with
// version 0, so two sign-ups racing for one name can't both win.
type UsernameClaim struct {
	UserID string `json:"userId"`
}

func (UsernameClaim) Index() map[string]string { return map[string]string{} }

// Goal says which side of the Target counts as met.
type Goal string

const (
	AtMost  Goal = "max" // a limit: beers, coffees, screen hours
	AtLeast Goal = "min" // a goal: pages, push-ups, glasses of water
	Record  Goal = ""    // just a daily record, no Target
)

// Habit is one thing a user records once a day.
type Habit struct {
	ID       string    `json:"id"`
	UserID   string    `json:"userId"`
	Name     string    `json:"name"`
	Unit     string    `json:"unit,omitempty"` // "beers", "km"; empty for plain counts
	Goal     Goal      `json:"goal,omitempty"`
	Plan     *Plan     `json:"plan,omitempty"` // the Target over time; nil unless Goal is set
	Calendar bool      `json:"calendar,omitempty"`
	Reminder Reminder  `json:"reminder"`
	Created  time.Time `json:"created"`
}

func (h Habit) Index() map[string]string {
	slot := ""
	if h.Reminder.On {
		slot = h.Reminder.Slot
	}
	return map[string]string{"UserID": h.UserID, "Slot": slot}
}

// HasTarget reports whether the habit has a Target on some day.
func (h Habit) HasTarget() bool { return h.Goal != Record && h.Plan != nil }

// Reminder is the daily push for one habit.
type Reminder struct {
	On bool   `json:"on"`
	At string `json:"at"` // local "15:04", on a quarter hour
	// Yesterday makes the push ask about the day before (beer: ask the
	// next morning), instead of the day it fires.
	Yesterday bool `json:"yesterday,omitempty"`
	// Slot is the UTC quarter hour ("15:04") of the next firing: the Tick
	// finds due reminders by equality on it (ADR 0004).
	Slot string `json:"slot,omitempty"`
	// LastFired is the local date of the last firing (sent or skipped
	// because the day was already logged).
	LastFired string `json:"lastFired,omitempty"`
}

// Entry is one day's value for one habit. Key: EntryKey.
type Entry struct {
	HabitID string    `json:"habitId"`
	UserID  string    `json:"userId"`
	Date    string    `json:"date"` // local "2006-01-02"
	Value   float64   `json:"value"`
	Updated time.Time `json:"updated"`
}

func (e Entry) Index() map[string]string { return map[string]string{"HabitID": e.HabitID} }

func EntryKey(habitID, date string) string { return habitID + "/" + date }

// Subscription is one browser's Web Push subscription.
// Key: a hash of the endpoint.
type Subscription struct {
	UserID    string    `json:"userId"`
	Endpoint  string    `json:"endpoint"`
	P256dh    string    `json:"p256dh"`
	Auth      string    `json:"auth"`
	Label     string    `json:"label,omitempty"` // "Firefox on Linux"
	Created   time.Time `json:"created"`
	LastSent  time.Time `json:"lastSent,omitzero"`
	LastError string    `json:"lastError,omitempty"`
	// Meters (rule 12): raw counts, kept across retries.
	Sent   int `json:"sent"`
	Failed int `json:"failed"`
	// Strikes counts consecutive failures; at maxStrikes the
	// subscription is dropped (rule 10: pause what keeps failing).
	Strikes int `json:"strikes,omitempty"`
}

func (s Subscription) Index() map[string]string { return map[string]string{"UserID": s.UserID} }

// Meta holds small singleton records: the last Tick, sign-up counters.
type Meta struct {
	At    time.Time `json:"at,omitzero"`
	N     int       `json:"n,omitempty"`
	Notes string    `json:"notes,omitempty"`
}

func (Meta) Index() map[string]string { return map[string]string{} }

// Store is the app's tables.
type Store struct {
	Users     kv.Table[User]
	Usernames kv.Table[UsernameClaim]
	Habits    kv.Table[Habit]
	Entries   kv.Table[Entry]
	Subs      kv.Table[Subscription]
	Meta      kv.Table[Meta]
}

// NewStore opens the app's tables on b.
func NewStore(b kv.Backend) Store {
	return Store{
		Users:     kv.NewTable[User](b, "User"),
		Usernames: kv.NewTable[UsernameClaim](b, "Username"),
		Habits:    kv.NewTable[Habit](b, "Habit"),
		Entries:   kv.NewTable[Entry](b, "Entry"),
		Subs:      kv.NewTable[Subscription](b, "PushSub"),
		Meta:      kv.NewTable[Meta](b, "Meta"),
	}
}

// NormUsername is the uniqueness key of a username.
func NormUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
