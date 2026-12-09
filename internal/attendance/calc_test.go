package attendance

import (
	"testing"
	"time"
)

func lagos(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, Lagos)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCompute(t *testing.T) {
	r := DefaultRules
	out := lagos("2026-12-04 16:30")
	cases := []struct {
		name           string
		in             string
		out            *time.Time
		late, early, w int
	}{
		{"on time inside grace", "2026-12-04 08:14", nil, 0, 0, 0},
		{"exactly at grace end", "2026-12-04 08:15", nil, 0, 0, 0},
		{"late counts from start", "2026-12-04 08:20", nil, 20, 0, 0},
		{"early and worked", "2026-12-04 08:00", &out, 0, 30, 510},
	}
	for _, c := range cases {
		f := Compute("2026-12-04", r, lagos(c.in), c.out)
		if f.LateMinutes != c.late || f.EarlyMinutes != c.early || f.WorkedMinutes != c.w {
			t.Errorf("%s: got %+v", c.name, f)
		}
	}
}

func TestWorkDateUsesLagos(t *testing.T) {
	// 23:30 UTC on the 3rd is 00:30 on the 4th in Lagos.
	if d := WorkDate(time.Date(2026, 12, 3, 23, 30, 0, 0, time.UTC)); d != "2026-12-04" {
		t.Fatalf("got %s", d)
	}
}

func TestValidateTimes(t *testing.T) {
	in := lagos("2026-12-04 08:00")
	before := lagos("2026-12-04 07:00")
	if ValidateTimes("2026-12-05", in, nil) == nil {
		t.Error("check-in on another day accepted")
	}
	if ValidateTimes("2026-12-04", in, &before) == nil {
		t.Error("check-out before check-in accepted")
	}
	if err := ValidateTimes("2026-12-04", in, nil); err != nil {
		t.Error(err)
	}
}

func TestParseClock(t *testing.T) {
	if c, err := ParseClock("08:30:00"); err != nil || c != 510 || c.String() != "08:30" {
		t.Fatalf("%v %v", c, err)
	}
	if _, err := ParseClock("25:00"); err == nil {
		t.Fatal("accepted 25:00")
	}
}
