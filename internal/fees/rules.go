// Package fees holds the rules for monthly customer fees: billing months,
// due dates and when reminders go out. All dates are Africa/Lagos days.
package fees

import "time"

// Lagos is West Africa Time (UTC+1, no daylight saving).
var Lagos = time.FixedZone("WAT", 3600)

// Today is the current Lagos day at midnight (as a UTC-free civil date).
func Today(now time.Time) time.Time {
	l := now.In(Lagos)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// MonthStart is the first day of t's month.
func MonthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// DueDate is the due day within period's month, moved back to the month's
// last day when the month is shorter (due on the 31st → 30 April, 28 February).
func DueDate(period time.Time, dueDay int) time.Time {
	last := MonthStart(period).AddDate(0, 1, -1).Day()
	if dueDay > last {
		dueDay = last
	}
	return time.Date(period.Year(), period.Month(), dueDay, 0, 0, 0, 0, time.UTC)
}

// BillMonths lists the months to bill from start to the current month,
// stopping at end (inclusive) when it is set.
func BillMonths(start time.Time, end *time.Time, today time.Time) []time.Time {
	var out []time.Time
	last := MonthStart(today)
	if end != nil && end.Before(last) {
		last = MonthStart(*end)
	}
	for m := MonthStart(start); !m.After(last); m = m.AddDate(0, 1, 0) {
		out = append(out, m)
		if len(out) > 120 { // ten years is plenty; guards against bad data
			break
		}
	}
	return out
}

// Reminder kinds.
const (
	Upcoming = "upcoming"
	DueToday = "due"
	Overdue  = "overdue"
)

// ReminderFor says which reminder, if any, an unpaid bill gets today:
// `daysBefore` days ahead of the due date, on the due date, the day after,
// then once a week for eight weeks.
func ReminderFor(today, due time.Time, daysBefore int) string {
	days := int(today.Sub(due).Hours() / 24)
	switch {
	case days == 0:
		return DueToday
	case days < 0 && daysBefore > 0 && -days == daysBefore:
		return Upcoming
	case days == 1 || (days > 1 && days <= 56 && days%7 == 0):
		return Overdue
	}
	return ""
}

// IsOverdue reports whether an unpaid bill is past its due date.
func IsOverdue(today, due time.Time) bool { return today.After(due) }
