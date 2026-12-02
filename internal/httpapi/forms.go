package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nicocesar/habits/internal/habit"
)

// formView is the new/edit habit form, as strings so a rejected form
// comes back exactly as typed.
type formView struct {
	ID, Name, Unit, Goal                 string
	From, To, Start, End, Step           string
	Taper                                bool
	Calendar, CalendarOn, CalendarLinked bool
	Reminder                             bool
	At                                   string
	Yesterday                            bool
	Times                                []string
	PushReady                            bool
	Welcome                              bool
	Error                                string
}

var quarterHours = func() []string {
	var out []string
	for h := 0; h < 24; h++ {
		for _, m := range []int{0, 15, 30, 45} {
			out = append(out, fmt.Sprintf("%02d:%02d", h, m))
		}
	}
	return out
}()

func (s *Server) formBase(r *http.Request) formView {
	u, _ := s.user(r)
	v := formView{Times: quarterHours, PushReady: s.cfg.VAPIDPublic != "", Calendar: s.cfg.Cal != nil}
	if v.Calendar {
		if cv, err := s.svc.Calendar(r.Context(), u); err == nil {
			v.CalendarLinked = cv.Bound
		}
	}
	return v
}

func (s *Server) handleNewHabit(w http.ResponseWriter, r *http.Request) {
	u, _ := s.user(r)
	v := s.formBase(r)
	v.Welcome = r.FormValue("welcome") != ""
	v.Goal = string(habit.Record)
	v.From = habit.Today(u.Loc(), time.Now())
	v.At = "21:00"
	v.Reminder = v.PushReady
	v.CalendarOn = v.Calendar
	s.render(w, r, "habit_form", http.StatusOK, v)
}

func (s *Server) handleEditHabit(w http.ResponseWriter, r *http.Request) {
	u, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	v := s.formBase(r)
	v.ID, v.Name, v.Unit, v.Goal = h.ID, h.Name, h.Unit, string(h.Goal)
	v.From = habit.Today(u.Loc(), time.Now())
	if p := h.Plan; p != nil {
		v.From, v.To, v.Start = p.From, p.To, habit.Num(p.Start)
		v.Taper = p.To != ""
		if v.Taper {
			v.End = habit.Num(p.End)
		}
		if p.Step > 0 && p.Step != 1 {
			v.Step = habit.Num(p.Step)
		}
	}
	v.CalendarOn = h.Calendar
	v.Reminder, v.At, v.Yesterday = h.Reminder.On, h.Reminder.At, h.Reminder.Yesterday
	if v.At == "" {
		v.At = "21:00"
	}
	s.render(w, r, "habit_form", http.StatusOK, v)
}

// readForm turns the posted form into a Habit, or a message about the
// first field that can't be read.
func readForm(r *http.Request) (formView, habit.Habit, string) {
	f := formView{
		Name: r.FormValue("name"), Unit: r.FormValue("unit"), Goal: r.FormValue("goal"),
		From: r.FormValue("from"), To: r.FormValue("to"), Start: r.FormValue("start"),
		End: r.FormValue("end"), Step: r.FormValue("step"), Taper: r.FormValue("taper") != "",
		CalendarOn: r.FormValue("calendar") != "",
		Reminder:   r.FormValue("reminder") != "", At: r.FormValue("at"), Yesterday: r.FormValue("yesterday") != "",
	}
	h := habit.Habit{
		Name: f.Name, Unit: f.Unit, Goal: habit.Goal(f.Goal), Calendar: f.CalendarOn,
		Reminder: habit.Reminder{On: f.Reminder, At: f.At, Yesterday: f.Yesterday},
	}
	if h.Goal == habit.Record {
		return f, h, ""
	}
	num := func(s, what string) (float64, string) {
		if strings.TrimSpace(s) == "" {
			return 0, ""
		}
		v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(s), ",", "."), 64)
		if err != nil {
			return 0, "The " + what + " should be a number."
		}
		return v, ""
	}
	p := &habit.Plan{From: f.From}
	var msg string
	if strings.TrimSpace(f.Start) == "" {
		return f, h, "Give the daily target a number."
	}
	if p.Start, msg = num(f.Start, "target"); msg != "" {
		return f, h, msg
	}
	if p.Step, msg = num(f.Step, "rounding step"); msg != "" {
		return f, h, msg
	}
	if f.Taper {
		if strings.TrimSpace(f.End) == "" || f.To == "" {
			return f, h, "A changing target needs a final number and the date to reach it."
		}
		if p.End, msg = num(f.End, "final target"); msg != "" {
			return f, h, msg
		}
		p.To = f.To
	}
	h.Plan = p
	return f, h, ""
}

func (s *Server) handleCreateHabit(w http.ResponseWriter, r *http.Request) {
	s.saveHabit(w, r, "")
}

func (s *Server) handleUpdateHabit(w http.ResponseWriter, r *http.Request) {
	_, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	s.saveHabit(w, r, h.ID)
}

func (s *Server) saveHabit(w http.ResponseWriter, r *http.Request, id string) {
	u, _ := s.user(r)
	f, h, msg := readForm(r)
	h.ID = id
	again := func(msg string) {
		v := s.formBase(r)
		f.ID, f.Times, f.PushReady, f.Calendar, f.CalendarLinked = id, v.Times, v.PushReady, v.Calendar, v.CalendarLinked
		f.Error = msg
		s.render(w, r, "habit_form", http.StatusBadRequest, f)
	}
	if msg != "" {
		again(msg)
		return
	}
	saved, err := s.svc.SaveHabit(r.Context(), u, h)
	if err != nil {
		s.userErr(w, r, err, again)
		return
	}
	http.Redirect(w, r, "/#h-"+saved.ID, http.StatusSeeOther)
}

func (s *Server) handleDeleteHabit(w http.ResponseWriter, r *http.Request) {
	u, h, ok := s.loadHabit(w, r)
	if !ok {
		return
	}
	if r.FormValue("confirm") != "yes" {
		http.Redirect(w, r, "/habits/"+h.ID+"/edit", http.StatusSeeOther)
		return
	}
	if err := s.svc.DeleteHabit(r.Context(), u, h.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
