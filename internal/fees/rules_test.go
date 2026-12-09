package fees

import (
	"testing"
	"time"
)

func d(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

func TestDueDateClampsShortMonths(t *testing.T) {
	for in, want := range map[string]string{"2026-02-01": "2026-02-28", "2028-02-01": "2028-02-29", "2026-04-01": "2026-04-30", "2026-05-01": "2026-05-31"} {
		if got := DueDate(d(in), 31).Format("2006-01-02"); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
	if got := DueDate(d("2026-11-01"), 5).Format("2006-01-02"); got != "2026-11-05" {
		t.Error(got)
	}
}

func TestBillMonths(t *testing.T) {
	ms := BillMonths(d("2026-09-01"), nil, d("2026-12-04"))
	if len(ms) != 4 || ms[3] != d("2026-12-01") {
		t.Fatalf("%v", ms)
	}
	end := d("2026-10-01")
	if ms := BillMonths(d("2026-09-01"), &end, d("2026-12-04")); len(ms) != 2 {
		t.Fatalf("end ignored: %v", ms)
	}
	if ms := BillMonths(d("2027-01-01"), nil, d("2026-12-04")); len(ms) != 0 {
		t.Fatalf("future start billed: %v", ms)
	}
}

func TestReminderFor(t *testing.T) {
	due := d("2026-12-05")
	cases := map[string]string{
		"2026-12-01": "", "2026-12-02": Upcoming, "2026-12-05": DueToday, "2026-12-06": Overdue,
		"2026-12-08": "", "2026-12-12": Overdue, "2026-12-19": Overdue, "2027-01-30": Overdue, "2027-02-06": "",
	}
	for day, want := range cases {
		if got := ReminderFor(d(day), due, 3); got != want {
			t.Errorf("%s: got %q want %q", day, got, want)
		}
	}
	if got := ReminderFor(d("2026-12-05"), due, 0); got != DueToday {
		t.Error(got)
	}
}

func TestTodayUsesLagos(t *testing.T) {
	if got := Today(time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)); got != d("2026-12-01") {
		t.Fatal(got)
	}
}
