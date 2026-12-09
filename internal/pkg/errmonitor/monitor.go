// Package errmonitor keeps an in-memory picture of recent failures so that
// recurring problems are noticed and critical ones raise an alert.
//
// It holds no personal data: only codes, routes, statuses, providers and
// request IDs. Each API instance keeps its own picture; ship the structured
// logs (every alert carries alert=true) to your log platform for a fleet view.
package errmonitor

import (
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Event is one failed request or background operation.
type Event struct {
	Time      time.Time `json:"time"`
	Code      string    `json:"code"`
	Category  string    `json:"category"`
	Severity  string    `json:"severity"`
	Status    int       `json:"status"`
	Method    string    `json:"method,omitempty"`
	Route     string    `json:"route,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	RequestID string    `json:"request_id,omitempty"`
}

// Alert is raised for critical failures and for recurring errors.
type Alert struct {
	Reason      string `json:"reason"` // "critical" or "recurring"
	Fingerprint string `json:"fingerprint"`
	Count       int    `json:"count"`
	Window      string `json:"window"`
	Last        Event  `json:"last"`
}

// Recurring is a fingerprint and how often it happened in the window.
type Recurring struct {
	Fingerprint string    `json:"fingerprint"`
	Count       int       `json:"count"`
	LastSeen    time.Time `json:"last_seen"`
	Severity    string    `json:"severity"`
}

// Report is a point-in-time summary for administrators.
type Report struct {
	Since            time.Time      `json:"since"`
	Window           string         `json:"window"`
	TotalsByCode     map[string]int `json:"totals_by_code"`
	TotalsByCategory map[string]int `json:"totals_by_category"`
	ProviderFailures map[string]int `json:"provider_failures"`
	Recurring        []Recurring    `json:"recurring"`
	Recent           []Event        `json:"recent"`
}

type Monitor struct {
	mu         sync.Mutex
	now        func() time.Time
	window     time.Duration
	threshold  int
	cooldown   time.Duration
	onAlert    func(Alert)
	since      time.Time
	hits       map[string][]time.Time
	lastSev    map[string]string
	lastAlert  map[string]time.Time
	byCode     map[string]int
	byCategory map[string]int
	providers  map[string]int
	recent     []Event
	recentCap  int
}

// Options configure a Monitor. Zero values get sensible defaults.
type Options struct {
	Window    time.Duration // recurring-error window (default 5m)
	Threshold int           // errors per fingerprint in the window before alerting (default 10)
	Cooldown  time.Duration // minimum gap between alerts per fingerprint (default 15m)
	OnAlert   func(Alert)   // default: structured log at ERROR with alert=true
	Now       func() time.Time
}

func New(o Options) *Monitor {
	if o.Window <= 0 {
		o.Window = 5 * time.Minute
	}
	if o.Threshold <= 0 {
		o.Threshold = 10
	}
	if o.Cooldown <= 0 {
		o.Cooldown = 15 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.OnAlert == nil {
		o.OnAlert = LogAlert
	}
	return &Monitor{
		now: o.Now, window: o.Window, threshold: o.Threshold, cooldown: o.Cooldown, onAlert: o.OnAlert,
		since: o.Now(), hits: map[string][]time.Time{}, lastSev: map[string]string{}, lastAlert: map[string]time.Time{},
		byCode: map[string]int{}, byCategory: map[string]int{}, providers: map[string]int{}, recentCap: 200,
	}
}

// Default is the process-wide monitor used by the API middleware.
var Default = New(Options{})

// LogAlert is the default alert sink.
func LogAlert(a Alert) {
	slog.Error("ALERT: "+a.Reason+" failure",
		"alert", true,
		"alert_reason", a.Reason,
		"fingerprint", a.Fingerprint,
		"count", a.Count,
		"window", a.Window,
		"code", a.Last.Code,
		"status", a.Last.Status,
		"route", a.Last.Route,
		"provider", a.Last.Provider,
		"request_id", a.Last.RequestID,
	)
}

func fingerprint(e Event) string {
	fp := e.Code + " " + e.Method + " " + e.Route
	if e.Provider != "" {
		fp += " provider=" + e.Provider
	}
	return fp
}

// Record notes an event. Expected user mistakes (severity info) are counted
// but never alert.
func (m *Monitor) Record(e Event) {
	if e.Time.IsZero() {
		e.Time = m.now()
	}
	fp := fingerprint(e)

	m.mu.Lock()
	m.byCode[e.Code]++
	m.byCategory[e.Category]++
	if e.Provider != "" {
		m.providers[e.Provider]++
	}
	m.recent = append(m.recent, e)
	if len(m.recent) > m.recentCap {
		m.recent = m.recent[len(m.recent)-m.recentCap:]
	}

	cutoff := e.Time.Add(-m.window)
	hs := append(m.hits[fp], e.Time)
	i := 0
	for i < len(hs) && hs[i].Before(cutoff) {
		i++
	}
	hs = hs[i:]
	m.hits[fp] = hs
	m.lastSev[fp] = e.Severity

	var alert *Alert
	cooledDown := e.Time.Sub(m.lastAlert[fp]) >= m.cooldown
	switch {
	case e.Severity == "critical" && cooledDown:
		alert = &Alert{Reason: "critical", Fingerprint: fp, Count: len(hs), Window: m.window.String(), Last: e}
	case (e.Severity == "error" || e.Severity == "warning") && len(hs) >= m.threshold && cooledDown:
		alert = &Alert{Reason: "recurring", Fingerprint: fp, Count: len(hs), Window: m.window.String(), Last: e}
	}
	if alert != nil {
		m.lastAlert[fp] = e.Time
	}
	m.mu.Unlock()

	if alert != nil {
		m.onAlert(*alert)
	}
}

// Snapshot returns a copy of the current picture.
func (m *Monitor) Snapshot() Report {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	cutoff := now.Add(-m.window)

	r := Report{
		Since: m.since, Window: m.window.String(),
		TotalsByCode: copyMap(m.byCode), TotalsByCategory: copyMap(m.byCategory), ProviderFailures: copyMap(m.providers),
	}
	for fp, hs := range m.hits {
		n := 0
		var last time.Time
		for _, t := range hs {
			if !t.Before(cutoff) {
				n++
				last = t
			}
		}
		if n > 0 && m.lastSev[fp] != "info" {
			r.Recurring = append(r.Recurring, Recurring{Fingerprint: fp, Count: n, LastSeen: last, Severity: m.lastSev[fp]})
		}
	}
	sort.Slice(r.Recurring, func(i, j int) bool { return r.Recurring[i].Count > r.Recurring[j].Count })

	start := 0
	if len(m.recent) > 50 {
		start = len(m.recent) - 50
	}
	r.Recent = make([]Event, 0, len(m.recent)-start)
	for i := len(m.recent) - 1; i >= start; i-- { // newest first
		r.Recent = append(r.Recent, m.recent[i])
	}
	return r
}

func copyMap(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
