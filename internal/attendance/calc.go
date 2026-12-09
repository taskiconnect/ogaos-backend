// Package attendance holds the rules for staff attendance: which day a
// check-in belongs to, and how lateness, early departure and hours worked are
// worked out. All times are Africa/Lagos.
package attendance

import (
	"fmt"
	"time"
)

// Lagos is West Africa Time (UTC+1, no daylight saving).
var Lagos = time.FixedZone("WAT", 3600)

// Rules are a business's normal hours.
type Rules struct {
	Start        Clock // e.g. 08:00
	End          Clock // e.g. 17:00
	GraceMinutes int   // arriving within this many minutes of Start is not late
}

// Clock is a time of day in minutes after midnight.
type Clock int

func ParseClock(s string) (Clock, error) {
	var h, m, sec int
	n, _ := fmt.Sscanf(s, "%d:%d:%d", &h, &m, &sec)
	if n < 2 || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid time %q, use HH:MM", s)
	}
	return Clock(h*60 + m), nil
}

func (c Clock) String() string { return fmt.Sprintf("%02d:%02d", int(c)/60, int(c)%60) }

// DefaultRules apply until the owner sets the business hours.
var DefaultRules = Rules{Start: 8 * 60, End: 17 * 60, GraceMinutes: 15}

// WorkDate is the Lagos calendar day of t, as YYYY-MM-DD.
func WorkDate(t time.Time) string { return t.In(Lagos).Format("2006-01-02") }

// at returns the instant of clock c on the Lagos day `date`.
func at(date string, c Clock) time.Time {
	d, _ := time.ParseInLocation("2006-01-02", date, Lagos)
	return d.Add(time.Duration(c) * time.Minute)
}

// Figures are the derived numbers stored on a record.
type Figures struct {
	LateMinutes   int
	EarlyMinutes  int
	WorkedMinutes int
}

// Compute works out lateness, early departure and hours for a day.
// Lateness counts from the start time, but only once the grace period is
// exceeded (start 08:00, grace 15: 08:14 is on time, 08:20 is 20 minutes
// late). Early departure counts only once the person has checked out.
func Compute(date string, r Rules, checkIn time.Time, checkOut *time.Time) Figures {
	var f Figures
	start := at(date, r.Start)
	if checkIn.After(start.Add(time.Duration(r.GraceMinutes) * time.Minute)) {
		f.LateMinutes = int(checkIn.Sub(start) / time.Minute)
	}
	if checkOut != nil {
		if end := at(date, r.End); checkOut.Before(end) {
			f.EarlyMinutes = int(end.Sub(*checkOut) / time.Minute)
		}
		if w := checkOut.Sub(checkIn); w > 0 {
			f.WorkedMinutes = int(w / time.Minute)
		}
	}
	return f
}

// ValidateTimes checks owner-entered times for a day: check-in must fall on
// that day (Lagos), check-out after check-in and within 24 hours of it.
func ValidateTimes(date string, checkIn time.Time, checkOut *time.Time) error {
	if WorkDate(checkIn) != date {
		return fmt.Errorf("check-in time must be on %s", date)
	}
	if checkOut != nil {
		if !checkOut.After(checkIn) {
			return fmt.Errorf("check-out must be after check-in")
		}
		if checkOut.Sub(checkIn) > 24*time.Hour {
			return fmt.Errorf("check-out must be within 24 hours of check-in")
		}
	}
	return nil
}
