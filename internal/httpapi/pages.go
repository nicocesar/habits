package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nicocesar/habits/internal/habit"
)

// ---- views shared by pages ----------------------------------------------------

// tallyView draws a whole-number value as tally marks: groups of five.
type tallyView struct {
	Groups []int
	Show   bool
}

func tallyOf(v float64, logged bool) tallyView {
	if !logged || v != float64(int(v)) || v < 1 || v > 20 {
		return tallyView{}
	}
	t := tallyView{Show: true}
	for n := int(v); n > 0; n -= 5 {
		t.Groups = append(t.Groups, min(n, 5))
	}
	return t
}

// stripDay is one square of the recent-days strip.
type stripDay struct {
	Date, Letter, Class, Title, Href string
}

func dayClass(d habit.Day, today string) string {
	switch {
	case d.Date > today:
		return "future"
	case !d.Logged:
		return "unlogged"
	case !d.HasTarget:
		return "logged"
	case d.Met:
		return "met"
	}
	return "missed"
}

func dayTitle(h habit.Habit, d habit.Day) string {
	label := longDate(d.Date)
	parts := []string{label}
	if d.Logged {
		parts = append(parts, habit.Num(d.Value)+unitSuffix(h))
	} else {
		parts = append(parts, "not logged")
	}
	if d.HasTarget {
		parts = append(parts, "target "+habit.TargetText(h.Goal, d.Target))
	}
	return strings.Join(parts, " · ")
}

func unitSuffix(h habit.Habit) string {
	if h.Unit == "" {
		return ""
	}
	return " " + h.Unit
}

func longDate(date string) string {
	t, err := time.Parse(habit.DateFmt, date)
	if err != nil {
		return date
	}
	return t.Format("Mon, Jan 2")
}

func fullDate(date string) string {
	t, err := time.Parse(habit.DateFmt, date)
	if err != nil {
		return date
	}
	return t.Format("Monday, January 2")
}

// ---- home / today -------------------------------------------------------------

type cardView struct {
	ID, Name, Unit, Date string
	Value                string
	Logged               bool
	Tally                tallyView
	Target               string
	State                string // met | missed | open | record
	Step                 string
	Strip                []stripDay
	Streak               int
	Reminder             string
}

type todayView struct {
	Date, DateLabel string
	Cards           []cardView
	PushReady       bool // the server can send reminders
	WantsPush       bool // some habit has a reminder on
	VAPID           string
	PushKeys        string // this user's subscription keys, for push.js
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	u, ok := s.lookup(r)
	if !ok {
		s.render(w, r, "home", http.StatusOK, authView{Closed: s.cfg.SignupsClosed})
		return
	}
	s.svc.Touch(r.Context(), u, origin(r))
	r = withUser(r, u)
	ctx := r.Context()
	hs, err := s.svc.Habits(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	subs, err := s.svc.Subscriptions(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	today := habit.Today(u.Loc(), time.Now())
	v := todayView{Date: today, DateLabel: fullDate(today), PushReady: s.cfg.VAPIDPublic != "", VAPID: s.cfg.VAPIDPublic}
	for _, sub := range subs {
		v.PushKeys += sub.Key + " "
	}
	for _, h := range hs {
		entries, err := s.svc.Entries(ctx, h)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d := habit.DayOf(h, entries, today)
		c := cardView{
			ID: h.ID, Name: h.Name, Unit: h.Unit, Date: today,
			Value: habit.Num(d.Value), Logged: d.Logged, Tally: tallyOf(d.Value, d.Logged),
			Step: "1", Streak: habit.Streak(h, entries, today),
		}
		if h.Plan != nil && h.Plan.Step > 0 && h.Plan.Step < 1 {
			c.Step = habit.Num(h.Plan.Step)
		}
		switch {
		case !d.HasTarget:
			c.State = "record"
		case !d.Logged && h.Goal == habit.AtMost:
			c.State = "met" // nothing yet is under any limit
		case d.Met:
			c.State = "met"
		case !d.Logged:
			c.State = "open"
		default:
			c.State = "missed"
		}
		if d.HasTarget {
			c.Target = habit.TargetText(h.Goal, d.Target)
		}
		if h.Reminder.On {
			v.WantsPush = true
			c.Reminder = h.Reminder.At
		}
		for i := 13; i >= 0; i-- {
			date := habit.AddDays(today, -i)
			dd := habit.DayOf(h, entries, date)
			t, _ := time.Parse(habit.DateFmt, date)
			c.Strip = append(c.Strip, stripDay{
				Date: date, Letter: t.Format("Mon")[:1], Class: dayClass(dd, today),
				Title: dayTitle(h, dd), Href: "/habits/" + h.ID + "/log?date=" + date,
			})
		}
		v.Cards = append(v.Cards, c)
	}
	s.render(w, r, "today", http.StatusOK, v)
}

// ---- one habit: month grid and stats --------------------------------------------

type cellView struct {
	Day                  int
	In, Today            bool
	Class, Value, Target string
	Title, Href          string
}

type statView struct{ Label, Value string }

type habitView struct {
	ID, Name, Unit     string
	Goal               string
	Plan               string
	Month, Prev, Next  string
	Weeks              [][]cellView
	Stats              []statView
	Calendar, Reminder string
	TodayHref          string
}

func (s *Server) loadHabit(w http.ResponseWriter, r *http.Request) (habit.User, habit.Habit, bool) {
	u, _ := s.user(r)
	h, err := s.svc.Habit(r.Context(), u.ID, r.PathValue("id"))
	if errors.Is(err, habit.ErrNotFound) {
		s.notFound(w, r)
		return u, h, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return u, h, false
	}
	return u, h, true
}

func (s *Server) handleHabit(w http.ResponseWriter, r *http.Request) {
	u, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	entries, err := s.svc.Entries(r.Context(), h)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	today := habit.Today(u.Loc(), time.Now())
	month, err := time.Parse("2006-01", r.FormValue("m"))
	if err != nil {
		month, _ = time.Parse("2006-01", today[:7])
	}
	v := habitView{
		ID: h.ID, Name: h.Name, Unit: h.Unit, Plan: planText(h),
		Month:     month.Format("January 2006"),
		Prev:      month.AddDate(0, -1, 0).Format("2006-01"),
		TodayHref: "/habits/" + h.ID + "/log?date=" + today,
	}
	if next := month.AddDate(0, 1, 0); next.Format("2006-01") <= today[:7] {
		v.Next = next.Format("2006-01")
	}
	// Weeks start on Monday.
	first := month
	offset := (int(first.Weekday()) + 6) % 7
	start := first.AddDate(0, 0, -offset)
	for wk := 0; wk < 6; wk++ {
		var row []cellView
		for i := 0; i < 7; i++ {
			t := start.AddDate(0, 0, wk*7+i)
			date := t.Format(habit.DateFmt)
			d := habit.DayOf(h, entries, date)
			c := cellView{Day: t.Day(), In: t.Month() == month.Month(), Today: date == today, Class: dayClass(d, today), Title: dayTitle(h, d)}
			if d.Logged {
				c.Value = habit.Num(d.Value)
			}
			if d.HasTarget {
				c.Target = habit.TargetText(h.Goal, d.Target)
			}
			if date <= today {
				c.Href = "/habits/" + h.ID + "/log?date=" + date
			}
			row = append(row, c)
		}
		if wk >= 4 && !row[0].In {
			break
		}
		v.Weeks = append(v.Weeks, row)
	}
	v.Stats = stats(h, entries, today)
	if h.Calendar {
		v.Calendar = "Targets appear in your Google Calendar."
	}
	if h.Reminder.On {
		about := "that day"
		if h.Reminder.Yesterday {
			about = "the day before"
		}
		v.Reminder = fmt.Sprintf("Reminder at %s about %s.", h.Reminder.At, about)
	}
	s.render(w, r, "habit", http.StatusOK, v)
}

func planText(h habit.Habit) string {
	if !h.HasTarget() {
		return "A daily record, no target."
	}
	p := h.Plan
	unit := unitSuffix(h)
	kind := "At most"
	if h.Goal == habit.AtLeast {
		kind = "At least"
	}
	if p.To == "" {
		return fmt.Sprintf("%s %s%s a day, from %s.", kind, habit.Num(p.Start), unit, longDate(p.From))
	}
	return fmt.Sprintf("%s %s%s a day on %s, moving to %s%s by %s.", kind, habit.Num(p.Start), unit, longDate(p.From), habit.Num(p.End), unit, longDate(p.To))
}

func stats(h habit.Habit, entries map[string]habit.Entry, today string) []statView {
	window := func(n int) (sum float64, logged, met, targeted int) {
		for i := 0; i < n; i++ {
			d := habit.DayOf(h, entries, habit.AddDays(today, -i))
			if d.Logged {
				sum += d.Value
				logged++
			}
			if d.HasTarget && d.Logged {
				targeted++
				if d.Met {
					met++
				}
			}
		}
		return
	}
	var out []statView
	for _, n := range []int{7, 30} {
		sum, logged, met, targeted := window(n)
		avg := "–"
		if logged > 0 {
			avg = habit.Num(sum / float64(logged))
		}
		out = append(out, statView{fmt.Sprintf("Average, last %d days", n), avg})
		if h.HasTarget() {
			out = append(out, statView{fmt.Sprintf("On target, last %d days", n), fmt.Sprintf("%d of %d logged", met, targeted)})
		}
	}
	out = append(out, statView{"Streak", strconv.Itoa(habit.Streak(h, entries, today)) + " days"})
	out = append(out, statView{"Days logged", strconv.Itoa(len(entries))})
	return out
}

// ---- logging a day --------------------------------------------------------------

type logView struct {
	ID, Name, Unit  string
	Date, DateLabel string
	Value           string
	Logged          bool
	Target          string
	Prev, Next      string
	Step            string
	Error           string
}

func (s *Server) handleLogPage(w http.ResponseWriter, r *http.Request) {
	u, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	s.renderLog(w, r, u, h, r.FormValue("date"), "", http.StatusOK)
}

func (s *Server) renderLog(w http.ResponseWriter, r *http.Request, u habit.User, h habit.Habit, date, errMsg string, status int) {
	today := habit.Today(u.Loc(), time.Now())
	if _, err := time.Parse(habit.DateFmt, date); err != nil || date > today {
		date = today
	}
	entries, err := s.svc.Entries(r.Context(), h)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := habit.DayOf(h, entries, date)
	v := logView{
		ID: h.ID, Name: h.Name, Unit: h.Unit, Date: date, DateLabel: fullDate(date),
		Logged: d.Logged, Prev: habit.AddDays(date, -1), Error: errMsg, Step: "any",
	}
	if d.Logged {
		v.Value = habit.Num(d.Value)
	}
	if n := habit.AddDays(date, 1); n <= today {
		v.Next = n
	}
	if d.HasTarget {
		v.Target = habit.TargetText(h.Goal, d.Target) + unitSuffix(h)
	}
	s.render(w, r, "log", status, v)
}

func (s *Server) handleLog(w http.ResponseWriter, r *http.Request) {
	u, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	date := r.FormValue("date")
	clear := r.FormValue("clear") != ""
	var value float64
	if !clear {
		var err error
		value, err = strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(r.FormValue("value")), ",", "."), 64)
		if err != nil {
			s.renderLog(w, r, u, h, date, "Type a number, like 2 or 1.5.", http.StatusBadRequest)
			return
		}
	}
	if err := s.svc.SetEntry(r.Context(), u, h, date, value, clear); err != nil {
		s.userErr(w, r, err, func(msg string) { s.renderLog(w, r, u, h, date, msg, http.StatusBadRequest) })
		return
	}
	http.Redirect(w, r, safeNext(r.FormValue("next")), http.StatusSeeOther)
}

// handleAdd is the +/− button on the Today page.
func (s *Server) handleAdd(w http.ResponseWriter, r *http.Request) {
	u, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	delta, err := strconv.ParseFloat(r.FormValue("delta"), 64)
	if err != nil || delta == 0 || delta > 100 || delta < -100 {
		http.Error(w, "bad delta", http.StatusBadRequest)
		return
	}
	if err := s.svc.AddToEntry(r.Context(), u, h, r.FormValue("date"), delta); err != nil {
		s.userErr(w, r, err, func(msg string) { http.Error(w, msg, http.StatusBadRequest) })
		return
	}
	http.Redirect(w, r, "/#h-"+h.ID, http.StatusSeeOther)
}

// userErr shows a habit.UserError through show, anything else as a 500.
func (s *Server) userErr(w http.ResponseWriter, r *http.Request, err error, show func(string)) {
	var ue habit.UserError
	if errors.As(err, &ue) {
		show(ue.Error())
		return
	}
	if errors.Is(err, habit.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	s.serverError(w, r, err)
}
