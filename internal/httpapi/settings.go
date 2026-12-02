package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/nicocesar/habits/internal/habit"
	"github.com/nicocesar/habits/internal/kv"
	"github.com/nicocesar/habits/internal/webpush"
)

type deviceView struct {
	Key, Label, Added, LastSent, LastError string
	Sent, Failed                           int
}

type settingsView struct {
	Username, TimeZone string
	Devices            []deviceView
	PushReady          bool
	VAPID              string
	Calendar           habit.CalendarView
	CalendarName       string
	Notice, Error      string
	Section            string // which form an Error belongs to
	PushKeys           string // this user's subscription keys, for push.js
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	s.renderSettings(w, r, http.StatusOK, r.FormValue("notice"), "", "")
}

var notices = map[string]string{
	"tz":         "Time zone saved. Reminders and calendar events moved with it.",
	"password":   "Password changed. Other browsers are logged out.",
	"test":       "Test sent. It should show up in a few seconds.",
	"test1":      "Test sent to that device. It should show up in a few seconds.",
	"calendar":   "Google Calendar connected. Every habit with a target now shows its targets in a calendar called “%s” — give it a minute, and turn it on in Google Calendar's list if it's hidden.",
	"disconnect": "Google Calendar disconnected. The calendar is being removed from your account.",
	"device":     "Device removed.",
}

func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, status int, notice, section, errMsg string) {
	u, _ := s.user(r)
	ctx := r.Context()
	v := settingsView{
		Username: u.Username, TimeZone: u.TimeZone, PushReady: s.cfg.VAPIDPublic != "",
		VAPID: s.cfg.VAPIDPublic, CalendarName: s.svc.CalendarName, Section: section, Error: errMsg,
	}
	if n, ok := notices[notice]; ok {
		v.Notice = n
		if notice == "calendar" {
			v.Notice = fmt.Sprintf(n, s.svc.CalendarName)
		}
	}
	subs, err := s.svc.Subscriptions(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sort.Slice(subs, func(a, b int) bool { return subs[a].Created.Before(subs[b].Created) })
	loc := u.Loc()
	for _, sub := range subs {
		d := deviceView{Key: sub.Key, Label: sub.Label, Added: sub.Created.In(loc).Format("Jan 2, 2006"),
			LastError: sub.LastError, Sent: sub.Sent, Failed: sub.Failed}
		if d.Label == "" {
			d.Label = "A browser"
		}
		if !sub.LastSent.IsZero() {
			d.LastSent = sub.LastSent.In(loc).Format("Jan 2, 15:04")
		}
		v.Devices = append(v.Devices, d)
		v.PushKeys += sub.Key + " "
	}
	if v.Calendar, err = s.svc.Calendar(ctx, u); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, "settings", status, v)
}

func (s *Server) handleTimeZone(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if _, err := s.svc.SetTimeZone(r.Context(), u, r.FormValue("tz")); err != nil {
		s.userErr(w, r, err, func(msg string) { s.renderSettings(w, r, http.StatusBadRequest, "", "tz", msg) })
		return
	}
	http.Redirect(w, r, "/settings?notice=tz", http.StatusSeeOther)
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if r.FormValue("next") != r.FormValue("next2") {
		s.renderSettings(w, r, http.StatusBadRequest, "", "password", "The two new passwords don't match.")
		return
	}
	nu, err := s.svc.ChangePassword(r.Context(), u, r.FormValue("current"), r.FormValue("next"))
	if err != nil {
		s.userErr(w, r, err, func(msg string) { s.renderSettings(w, r, http.StatusBadRequest, "", "password", msg) })
		return
	}
	s.setSession(w, r, nu) // this browser stays signed in
	http.Redirect(w, r, "/settings?notice=password", http.StatusSeeOther)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if habit.NormUsername(r.FormValue("confirm")) != habit.NormUsername(u.Username) {
		s.renderSettings(w, r, http.StatusBadRequest, "", "delete", "Type your username exactly to delete the account.")
		return
	}
	if err := s.svc.DeleteAccount(r.Context(), u); err != nil {
		s.serverError(w, r, err)
		return
	}
	clearSession(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleSubscribe takes the JSON PushSubscription from static/push.js.
func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	var body struct {
		Subscription webpush.Subscription `json:"subscription"`
		Label        string               `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return
	}
	if err := s.svc.Subscribe(r.Context(), u, body.Subscription, body.Label); err != nil {
		s.userErr(w, r, err, func(msg string) { http.Error(w, msg, http.StatusBadRequest) })
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"ok":true}` + "\n"))
}

func (s *Server) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if err := s.svc.Unsubscribe(r.Context(), u, r.PathValue("key")); err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings?notice=device#reminders", http.StatusSeeOther)
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	n, err := s.svc.SendTest(r.Context(), u)
	if err == nil && n == 0 {
		err = habit.UserError("No device is signed up for reminders yet. Turn them on in this browser first.")
	}
	if err != nil {
		if _, ok := err.(habit.UserError); !ok {
			err = habit.UserError("The push service refused: " + err.Error())
		}
		s.userErr(w, r, err, func(msg string) { s.renderSettings(w, r, http.StatusBadRequest, "", "push", msg) })
		return
	}
	http.Redirect(w, r, "/settings?notice=test#reminders", http.StatusSeeOther)
}

// handlePushTestOne tests one device (the per-device "Test" button).
func (s *Server) handlePushTestOne(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if _, err := s.svc.SendTestTo(r.Context(), u, r.PathValue("key")); err != nil {
		if _, ok := err.(habit.UserError); !ok {
			err = habit.UserError("The push service refused: " + err.Error())
		}
		s.userErr(w, r, err, func(msg string) { s.renderSettings(w, r, http.StatusBadRequest, "", "push", msg) })
		return
	}
	http.Redirect(w, r, "/settings?notice=test1#reminders", http.StatusSeeOther)
}

// handleCalendarConnected is where gcalkit's OAuth callback returns: it
// binds the calendar and goes back to the settings page.
func (s *Server) handleCalendarConnected(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if r.FormValue("gcal") != "connected" {
		s.renderSettings(w, r, http.StatusOK, "", "calendar", "Google didn't connect: "+r.FormValue("error"))
		return
	}
	if err := s.svc.ConnectCalendar(r.Context(), u); err != nil {
		s.userErr(w, r, err, func(msg string) { s.renderSettings(w, r, http.StatusBadRequest, "", "calendar", msg) })
		return
	}
	http.Redirect(w, r, "/settings?notice=calendar#calendar", http.StatusSeeOther)
}

// handleCalendarAddAll puts every habit with a target in the calendar
// (the same step connecting does).
func (s *Server) handleCalendarAddAll(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if err := s.svc.ConnectCalendar(r.Context(), u); err != nil {
		s.userErr(w, r, err, func(msg string) { s.renderSettings(w, r, http.StatusBadRequest, "", "calendar", msg) })
		return
	}
	http.Redirect(w, r, "/settings?notice=calendar#calendar", http.StatusSeeOther)
}

func (s *Server) handleCalendarDisconnect(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	if err := s.svc.DisconnectCalendar(r.Context(), u); err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings?notice=disconnect#calendar", http.StatusSeeOther)
}

// ---- admin and tick ----------------------------------------------------------------

type adminView struct {
	LastTick, LastTickAgo, TickNotes string
	TickNever, TickLate              bool
	Users, Active7, Active30         int
	Habits, Reminders, Calendars     int
	Devices, Sent, Failed            int
	SignupsClosed, PushReady         bool
	CalendarReady                    bool
}

// handleAdmin shows counts only: never a user's habits or entries
// (ADR 0003).
func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st := s.svc.Store
	v := adminView{SignupsClosed: s.cfg.SignupsClosed, PushReady: s.cfg.VAPIDPublic != "", CalendarReady: s.cfg.Cal != nil}
	last, err := s.svc.LastTick(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := time.Now()
	if last.At.IsZero() {
		v.TickNever = true
	} else {
		v.LastTick = last.At.Format("2006-01-02 15:04:05 UTC")
		v.LastTickAgo = now.Sub(last.At).Round(time.Second).String()
		v.TickLate = now.Sub(last.At) > 40*time.Minute
		v.TickNotes = last.Notes
	}
	users, err := st.Users.List(ctx, kv.Query{})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v.Users = len(users)
	for _, u := range users {
		if now.Sub(u.Value.LastSeen) < 7*24*time.Hour {
			v.Active7++
		}
		if now.Sub(u.Value.LastSeen) < 30*24*time.Hour {
			v.Active30++
		}
	}
	hs, err := st.Habits.List(ctx, kv.Query{})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v.Habits = len(hs)
	for _, h := range hs {
		if h.Value.Reminder.On {
			v.Reminders++
		}
		if h.Value.Calendar {
			v.Calendars++
		}
	}
	subs, err := st.Subs.List(ctx, kv.Query{})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v.Devices = len(subs)
	for _, sub := range subs {
		v.Sent += sub.Value.Sent
		v.Failed += sub.Value.Failed
	}
	s.render(w, r, "admin", http.StatusOK, v)
}

// handleTick is Cloud Scheduler's every-15-minutes pass (rule 9): due
// reminders, then gcalkit's share. Always 200; errors are in the body.
func (s *Server) handleTick(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := map[string]any{}
	rem := s.svc.Tick(ctx)
	out["reminders"] = rem
	summary := fmt.Sprintf("reminders: %d due, %d sent, %d skipped, %d paused, %d errors", rem.Due, rem.Sent, rem.Skipped, rem.Paused, len(rem.Errors))
	if s.cfg.Cal != nil {
		g := s.cfg.Cal.Tick(ctx)
		out["gcal"] = g
		summary += fmt.Sprintf("; gcal: %d resumed, %d reconciles, %d reads, %d errors", g.Resumed, g.Reconciles, g.Reads, len(g.Errors))
	}
	s.svc.RecordTick(ctx, summary)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
