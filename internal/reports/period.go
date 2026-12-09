// Package reports builds the weekly and monthly business summaries.
//
// Timing (Africa/Lagos):
//   - Weekly: Sunday 00:00 to Saturday 23:59:59. Published every Saturday at
//     23:55, then recomputed once the week has closed so the last minutes count.
//   - Monthly: the 1st 00:00 to the last day 23:59:59. Published on the last
//     day of the month at 23:55, then finalised the same way.
//
// This file depends only on the standard library and is unit tested.
package reports

import (
	"fmt"
	"time"
)

// Lagos is West Africa Time (UTC+1, no daylight saving). A fixed zone avoids
// depending on the server's time-zone database.
var Lagos = time.FixedZone("WAT", 3600)

const (
	Weekly  = "weekly"
	Monthly = "monthly"

	publishBeforeEnd = 5 * time.Minute // 23:55 on the last day
)

// Period is a reporting period in Lagos time. End is exclusive (the first
// instant after the period).
type Period struct {
	Type  string
	Start time.Time
	End   time.Time
}

// LastDay is the final calendar day of the period (inclusive).
func (p Period) LastDay() time.Time { return p.End.AddDate(0, 0, -1) }

// PublishAt is when the summary first becomes available (23:55 on the last day).
func (p Period) PublishAt() time.Time { return p.End.Add(-publishBeforeEnd) }

// Key identifies the period for storage (type and first day).
func (p Period) Key() string { return p.Type + ":" + p.Start.Format("2006-01-02") }

// Label is the human title, e.g. "Week of 29 Nov – 5 Dec 2026" or "November 2026".
func (p Period) Label() string {
	if p.Type == Monthly {
		return p.Start.Format("January 2006")
	}
	last := p.LastDay()
	if p.Start.Year() != last.Year() {
		return fmt.Sprintf("Week of %s – %s", p.Start.Format("2 Jan 2006"), last.Format("2 Jan 2006"))
	}
	if p.Start.Month() != last.Month() {
		return fmt.Sprintf("Week of %s – %s", p.Start.Format("2 Jan"), last.Format("2 Jan 2006"))
	}
	return fmt.Sprintf("Week of %d – %s", p.Start.Day(), last.Format("2 Jan 2006"))
}

func midnight(t time.Time) time.Time {
	t = t.In(Lagos)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, Lagos)
}

// WeekContaining returns the Sunday-to-Saturday week that contains t.
func WeekContaining(t time.Time) Period {
	day := midnight(t)
	start := day.AddDate(0, 0, -int(day.Weekday())) // Sunday
	return Period{Type: Weekly, Start: start, End: start.AddDate(0, 0, 7)}
}

// MonthContaining returns the calendar month that contains t.
func MonthContaining(t time.Time) Period {
	t = t.In(Lagos)
	start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, Lagos)
	return Period{Type: Monthly, Start: start, End: start.AddDate(0, 1, 0)}
}

// Containing returns the period of the given type that contains t.
func Containing(periodType string, t time.Time) Period {
	if periodType == Monthly {
		return MonthContaining(t)
	}
	return WeekContaining(t)
}

// Previous returns the period immediately before p.
func (p Period) Previous() Period {
	return Containing(p.Type, p.Start.Add(-time.Second))
}

// Due returns the periods whose summaries should exist at now: the most
// recent period that has reached its publish time, for each type. Missed runs
// (for example after downtime) are therefore caught up on the next check.
func Due(now time.Time) []Period {
	var out []Period
	for _, typ := range []string{Weekly, Monthly} {
		p := Containing(typ, now)
		if now.Before(p.PublishAt()) {
			p = p.Previous()
		}
		out = append(out, p)
	}
	return out
}
