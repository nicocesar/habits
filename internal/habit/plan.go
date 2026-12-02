package habit

import (
	"errors"
	"math"
	"strconv"
	"time"
)

// DateFmt is how a day is written everywhere: keys, URLs, forms.
const DateFmt = "2006-01-02"

// Plan is a Target over time (ADR 0006): Start on From, moving in a
// straight line to End on To, rounded to Step, and End every day after.
// Without To it is a fixed Target of Start from From on.
type Plan struct {
	From  string  `json:"from"`         // first day with a Target
	To    string  `json:"to,omitempty"` // the day End is reached; empty: fixed
	Start float64 `json:"start"`
	End   float64 `json:"end,omitempty"`
	Step  float64 `json:"step,omitempty"` // rounding; 0 means 1
}

// Validate checks the dates and numbers.
func (p Plan) Validate() error {
	from, err := time.Parse(DateFmt, p.From)
	if err != nil {
		return errors.New("the plan needs a start date")
	}
	if p.Start < 0 || p.End < 0 {
		return errors.New("targets can't be negative")
	}
	if p.Step < 0 {
		return errors.New("the rounding step can't be negative")
	}
	if p.To != "" {
		to, err := time.Parse(DateFmt, p.To)
		if err != nil {
			return errors.New("the end date isn't a date")
		}
		if !to.After(from) {
			return errors.New("the end date must come after the start date")
		}
	}
	return nil
}

// Target returns the Target on date, and false before the plan starts.
func (p *Plan) Target(date string) (float64, bool) {
	if p == nil || date < p.From {
		return 0, false
	}
	if p.To == "" {
		return p.Start, true
	}
	if date >= p.To {
		return p.End, true
	}
	from, _ := time.Parse(DateFmt, p.From)
	to, _ := time.Parse(DateFmt, p.To)
	d, err := time.Parse(DateFmt, date)
	if err != nil {
		return 0, false
	}
	span := to.Sub(from).Hours() / 24
	done := d.Sub(from).Hours() / 24
	v := p.Start + (p.End-p.Start)*done/span
	step := p.Step
	if step <= 0 {
		step = 1
	}
	return Round(math.Round(v/step) * step), true
}

// Met reports whether value meets target under goal.
func Met(goal Goal, value, target float64) bool {
	switch goal {
	case AtMost:
		return value <= target+1e-9
	case AtLeast:
		return value >= target-1e-9
	}
	return true
}

// Round drops float noise below a hundredth.
func Round(v float64) float64 { return math.Round(v*100) / 100 }

// Num writes a value without trailing zeros: 3, 2.5, 0.25.
func Num(v float64) string { return strconv.FormatFloat(Round(v), 'f', -1, 64) }

// TargetText is "≤ 3" or "≥ 10".
func TargetText(goal Goal, t float64) string {
	switch goal {
	case AtMost:
		return "≤ " + Num(t)
	case AtLeast:
		return "≥ " + Num(t)
	}
	return Num(t)
}

// Today is the user's local date at now.
func Today(loc *time.Location, now time.Time) string { return now.In(loc).Format(DateFmt) }

// AddDays shifts a date by n days.
func AddDays(date string, n int) string {
	d, err := time.Parse(DateFmt, date)
	if err != nil {
		return date
	}
	return d.AddDate(0, 0, n).Format(DateFmt)
}

// DayStart is local midnight of date in loc.
func DayStart(date string, loc *time.Location) time.Time {
	d, _ := time.ParseInLocation(DateFmt, date, loc)
	return d
}
