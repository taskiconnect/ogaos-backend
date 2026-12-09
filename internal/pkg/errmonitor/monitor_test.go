package errmonitor

import (
	"testing"
	"time"
)

func TestCriticalAlertsImmediatelyWithCooldown(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var alerts []Alert
	m := New(Options{Now: func() time.Time { return now }, OnAlert: func(a Alert) { alerts = append(alerts, a) }})

	e := Event{Code: "SERVICE_UNAVAILABLE", Severity: "critical", Status: 503, Method: "POST", Route: "/api/v1/sales"}
	m.Record(e)
	m.Record(e)
	if len(alerts) != 1 || alerts[0].Reason != "critical" {
		t.Fatalf("want one critical alert, got %+v", alerts)
	}
	now = now.Add(16 * time.Minute)
	m.Record(Event{Code: "SERVICE_UNAVAILABLE", Severity: "critical", Status: 503, Method: "POST", Route: "/api/v1/sales", Time: now})
	if len(alerts) != 2 {
		t.Fatalf("alert should repeat after cooldown, got %d", len(alerts))
	}
}

func TestRecurringErrorsAlertAtThreshold(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var alerts []Alert
	m := New(Options{Threshold: 3, Now: func() time.Time { return now }, OnAlert: func(a Alert) { alerts = append(alerts, a) }})
	for i := 0; i < 5; i++ {
		m.Record(Event{Code: "INTERNAL_ERROR", Severity: "error", Status: 500, Route: "/api/v1/invoices", Time: now})
	}
	if len(alerts) != 1 || alerts[0].Reason != "recurring" || alerts[0].Count != 3 {
		t.Fatalf("got %+v", alerts)
	}
}

func TestUserMistakesNeverAlert(t *testing.T) {
	var alerts int
	m := New(Options{Threshold: 2, OnAlert: func(Alert) { alerts++ }})
	for i := 0; i < 50; i++ {
		m.Record(Event{Code: "VALIDATION_FAILED", Severity: "info", Status: 400})
	}
	if alerts != 0 {
		t.Fatal("info events must not alert")
	}
	r := m.Snapshot()
	if r.TotalsByCode["VALIDATION_FAILED"] != 50 {
		t.Fatalf("totals: %+v", r.TotalsByCode)
	}
	if len(r.Recurring) != 0 {
		t.Fatal("info events are not listed as recurring problems")
	}
	if len(r.Recent) != 50 {
		t.Fatalf("recent: %d", len(r.Recent))
	}
}

func TestOldHitsLeaveTheWindow(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var alerts int
	m := New(Options{Threshold: 3, Window: time.Minute, Now: func() time.Time { return now }, OnAlert: func(Alert) { alerts++ }})
	for i := 0; i < 5; i++ {
		m.Record(Event{Code: "PROVIDER_UNAVAILABLE", Severity: "error", Provider: "paystack", Time: now.Add(time.Duration(i) * 2 * time.Minute)})
	}
	if alerts != 0 {
		t.Fatal("spread-out errors should not count as recurring")
	}
	if m.Snapshot().ProviderFailures["paystack"] != 5 {
		t.Fatal("provider failures should be tracked")
	}
}
