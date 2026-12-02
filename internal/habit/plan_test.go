package habit

import "testing"

func TestPlanTaper(t *testing.T) {
	p := &Plan{From: "2026-12-01", To: "2027-02-23", Start: 4, End: 1, Step: 1} // 12 weeks
	cases := map[string]float64{
		"2026-12-01": 4, "2026-12-15": 4, "2027-01-05": 3, "2027-01-12": 3, "2027-01-13": 2,
		"2027-02-23": 1, "2028-01-01": 1,
	}
	for d, want := range cases {
		if got, ok := p.Target(d); !ok || got != want {
			t.Errorf("Target(%s) = %v,%v want %v", d, got, ok, want)
		}
	}
	if _, ok := p.Target("2026-11-30"); ok {
		t.Error("target before the plan starts")
	}
}

func TestPlanFixedAndHalfSteps(t *testing.T) {
	if v, _ := (&Plan{From: "2026-01-01", Start: 2}).Target("2030-01-01"); v != 2 {
		t.Errorf("fixed = %v", v)
	}
	p := &Plan{From: "2026-01-01", To: "2026-01-05", Start: 3, End: 1, Step: 0.5}
	if v, _ := p.Target("2026-01-03"); v != 2 {
		t.Errorf("mid = %v", v)
	}
	if v, _ := p.Target("2026-01-02"); v != 2.5 {
		t.Errorf("q1 = %v", v)
	}
}

func TestMet(t *testing.T) {
	if !Met(AtMost, 2, 2) || Met(AtMost, 3, 2) || !Met(AtLeast, 5, 5) || Met(AtLeast, 4, 5) {
		t.Fatal("Met")
	}
	if Num(2.50) != "2.5" || Num(3) != "3" || Num(0.1+0.2) != "0.3" {
		t.Fatal("Num")
	}
}
