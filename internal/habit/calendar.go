package habit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nicocesar/gcalkit"

	"github.com/nicocesar/habits/internal/kv"
)

// Calendar sync (ADR 0007): each day with a Target, from the plan's start
// to CalendarAhead days from today, is one all-day Item in the user's
// "Habits" calendar. Past days keep their event, rewritten with the logged
// value once there is one.

// itemID is the gcalkit ItemID of h's event on date.
func itemID(habitID, date string) string { return "h/" + habitID + "/" + date }

// wanted reports whether h has an event on date.
func wanted(h *Habit, date, today string) bool {
	if h == nil || !h.Calendar || !h.HasTarget() || date > AddDays(today, CalendarAhead) {
		return false
	}
	_, ok := h.Plan.Target(date)
	return ok
}

// item renders h's event on date.
func item(u User, h Habit, d Day) gcalkit.Item {
	loc := u.Loc()
	unit := ""
	if h.Unit != "" {
		unit = " " + h.Unit
	}
	it := gcalkit.Item{
		ID:     itemID(h.ID, d.Date),
		AllDay: true,
		Start:  DayStart(d.Date, loc),
		End:    DayStart(AddDays(d.Date, 1), loc),
	}
	target := TargetText(h.Goal, d.Target)
	desc := []string{fmt.Sprintf("Target for %s: %s%s.", d.Date, target, unit)}
	switch {
	case !d.Logged:
		it.Title = h.Name + " " + target
	case d.Met:
		it.Title = fmt.Sprintf("%s %s / %s ✓", h.Name, Num(d.Value), target)
		it.Color = gcalkit.Basil
		desc = append(desc, fmt.Sprintf("Logged: %s%s. Target met.", Num(d.Value), unit))
	default:
		it.Title = fmt.Sprintf("%s %s / %s ✗", h.Name, Num(d.Value), target)
		it.Color = gcalkit.Tomato
		desc = append(desc, fmt.Sprintf("Logged: %s%s. Over the target.", Num(d.Value), unit))
		if h.Goal == AtLeast {
			desc[len(desc)-1] = fmt.Sprintf("Logged: %s%s. Under the target.", Num(d.Value), unit)
		}
	}
	if u.Origin != "" {
		it.Link = u.Origin + "/habits/" + h.ID + "/log?date=" + d.Date
	}
	it.Description = strings.Join(desc, "\n")
	return it
}

// Items is gcalkit's Source: every event the user should have whose day
// overlaps [from, to). It reads the same records SetEntry and SaveHabit
// write, so Reconcile never removes what Put just added.
func (s *Service) Items(ctx context.Context, res gcalkit.ResourceID, from, to time.Time) ([]gcalkit.Item, error) {
	uid, ok := strings.CutPrefix(string(res), "user:")
	if !ok {
		return nil, fmt.Errorf("unknown resource %q", res)
	}
	u, err := s.User(ctx, uid)
	if errors.Is(err, ErrNotFound) {
		return nil, nil // deleted account: nothing belongs in Google
	}
	if err != nil {
		return nil, err
	}
	loc := u.Loc()
	today := Today(loc, s.now())
	first, last := from.In(loc).Format(DateFmt), to.In(loc).Format(DateFmt)
	hs, err := s.Habits(ctx, uid)
	if err != nil {
		return nil, err
	}
	var out []gcalkit.Item
	for _, h := range hs {
		if !h.Calendar || !h.HasTarget() {
			continue
		}
		entries, err := s.Entries(ctx, h)
		if err != nil {
			return nil, err
		}
		d := max(first, h.Plan.From)
		for ; d <= last; d = AddDays(d, 1) {
			if !wanted(&h, d, today) {
				if d > today {
					break
				}
				continue
			}
			if !DayStart(AddDays(d, 1), loc).After(from) || !DayStart(d, loc).Before(to) {
				continue
			}
			out = append(out, item(u, h, DayOf(h, entries, d)))
		}
	}
	return out, nil
}

// syncHabit moves h's events from old to now (either may be nil): days in
// the window that should exist are Put, the rest Removed.
func (s *Service) syncHabit(ctx context.Context, u User, old, now *Habit) {
	if s.Cal == nil {
		return
	}
	today := Today(u.Loc(), s.now())
	first := AddDays(today, -calendarBack)
	// Turning the calendar off or deleting the habit clears the past too.
	if old != nil && old.Calendar && old.HasTarget() && !wanted(now, today, today) {
		first = max(old.Plan.From, AddDays(today, -400))
	}
	var days []string
	for d := first; d <= AddDays(today, CalendarAhead); d = AddDays(d, 1) {
		if wanted(old, d, today) || wanted(now, d, today) {
			days = append(days, d)
		}
	}
	h := now
	if h == nil { // deleted: the old habit with the calendar off
		cp := *old
		cp.Calendar = false
		h = &cp
	}
	s.syncDays(ctx, u, h, days)
}

// syncDays Puts or Removes h's event on each of days.
func (s *Service) syncDays(ctx context.Context, u User, h *Habit, days []string) {
	if s.Cal == nil || len(days) == 0 {
		return
	}
	today := Today(u.Loc(), s.now())
	var entries map[string]Entry
	res := u.Resource()
	for _, d := range days {
		var err error
		if wanted(h, d, today) {
			if entries == nil {
				if entries, err = s.Entries(ctx, *h); err != nil {
					s.logf("calendar %s: %v", h.ID, err)
					return
				}
			}
			err = s.Cal.Put(ctx, res, item(u, *h, DayOf(*h, entries, d)))
		} else {
			err = s.Cal.Remove(ctx, res, itemID(h.ID, d))
		}
		if err != nil {
			s.logf("calendar %s %s: %v", h.ID, d, err)
		}
	}
}

// ConnectCalendar binds the user's Resource to their first working Google
// Connection, creating the "Habits" calendar.
func (s *Service) ConnectCalendar(ctx context.Context, u User) error {
	if s.Cal == nil {
		return UserError("Google Calendar isn't set up on this server.")
	}
	conns, err := s.Cal.Connections(ctx, u.ID)
	if err != nil {
		return err
	}
	for _, c := range conns {
		if c.Broken {
			continue
		}
		err := s.Cal.Bind(ctx, u.Resource(), gcalkit.Binding{
			Out:      &gcalkit.Outbound{Conn: c.ID, Name: s.CalendarName},
			TimeZone: u.TimeZone,
		})
		if err != nil {
			return err
		}
		// Connecting says "put my targets in the calendar": every habit
		// with a target joins it (ADR 0007); each can be taken out again.
		hs, err := s.Habits(ctx, u.ID)
		if err != nil {
			return err
		}
		for _, h := range hs {
			if !h.HasTarget() || h.Calendar {
				continue
			}
			h.Calendar = true
			if _, err := kv.Update(ctx, s.Store.Habits, h.ID, func(e *kv.Entry[Habit], exists bool) error {
				if !exists || e.Value.UserID != u.ID {
					return kv.ErrSkip
				}
				e.Value.Calendar = true
				return nil
			}); err != nil {
				return err
			}
		}
		// Bind's Reconcile fills gcalkit's Horizon, which starts a day
		// back; the recent past (with its logged values) is Put here.
		hs, err = s.Habits(ctx, u.ID)
		if err != nil {
			return err
		}
		for i := range hs {
			s.syncHabit(ctx, u, nil, &hs[i])
		}
		return nil
	}
	return UserError("Connect a Google account first.")
}

// DisconnectCalendar removes the calendar and revokes Google access.
func (s *Service) DisconnectCalendar(ctx context.Context, u User) error {
	if s.Cal == nil {
		return nil
	}
	conns, err := s.Cal.Connections(ctx, u.ID)
	if err != nil {
		return err
	}
	if err := s.Cal.Unbind(ctx, u.Resource()); err != nil {
		return err
	}
	for _, c := range conns {
		if err := s.Cal.Disconnect(ctx, c.ID); err != nil {
			return err
		}
	}
	return nil
}

// CalendarView is the settings page's calendar section.
type CalendarView struct {
	Enabled   bool // the server has a Google client
	Connected bool
	Email     string
	Bound     bool
	State     string
	Detail    string
	Pending   int
	Failed    []gcalkit.FailedItem
	Habits    []string // names of the habits shown in the calendar
	Missing   []string // habits with a target that aren't
}

// Calendar describes the user's calendar sync.
func (s *Service) Calendar(ctx context.Context, u User) (CalendarView, error) {
	v := CalendarView{Enabled: s.Cal != nil}
	if s.Cal == nil {
		return v, nil
	}
	conns, err := s.Cal.Connections(ctx, u.ID)
	if err != nil {
		return v, err
	}
	if len(conns) > 0 {
		v.Connected, v.Email = true, conns[0].Email
	}
	hs, err := s.Habits(ctx, u.ID)
	if err != nil {
		return v, err
	}
	for _, h := range hs {
		switch {
		case h.Calendar && h.HasTarget():
			v.Habits = append(v.Habits, h.Name)
		case h.HasTarget():
			v.Missing = append(v.Missing, h.Name)
		}
	}
	b, err := s.Cal.Binding(ctx, u.Resource())
	if err == nil && b.Out != nil {
		v.Bound = true
		st, err := s.Cal.Status(ctx, u.Resource())
		if err == nil {
			v.State, v.Detail, v.Pending, v.Failed = string(st.State), st.Detail, st.Pending, st.Failed
		}
	}
	return v, nil
}
