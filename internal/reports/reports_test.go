package reports

import (
	"strings"
	"testing"
	"time"
)

func lagos(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, Lagos)
}

func TestWeekIsSundayToSaturday(t *testing.T) {
	// Wednesday 2 December 2026
	p := WeekContaining(lagos(2026, 12, 2, 10, 0))
	if p.Start != lagos(2026, 11, 29, 0, 0) || p.End != lagos(2026, 12, 6, 0, 0) {
		t.Fatalf("week %v – %v", p.Start, p.End)
	}
	if p.Start.Weekday() != time.Sunday || p.LastDay().Weekday() != time.Saturday {
		t.Fatal("weeks must run Sunday to Saturday")
	}
	if got := p.PublishAt(); got != lagos(2026, 12, 5, 23, 55) {
		t.Fatalf("publish at %v, want Saturday 23:55", got)
	}
	if p.Label() != "Week of 29 Nov – 5 Dec 2026" {
		t.Fatalf("label %q", p.Label())
	}
}

func TestMonthPublishesOnLastDayAt2355(t *testing.T) {
	p := MonthContaining(lagos(2026, 2, 10, 9, 0))
	if p.PublishAt() != lagos(2026, 2, 28, 23, 55) {
		t.Fatalf("publish %v", p.PublishAt())
	}
	if p.Label() != "February 2026" {
		t.Fatalf("label %q", p.Label())
	}
}

func TestDueBeforeAndAfterPublishTime(t *testing.T) {
	// Saturday 5 Dec 2026 at 23:54: this week is not due yet; last week is.
	due := Due(lagos(2026, 12, 5, 23, 54))
	if due[0].Start != lagos(2026, 11, 22, 0, 0) {
		t.Fatalf("weekly due %v", due[0].Start)
	}
	// At 23:55 the current week becomes due.
	due = Due(lagos(2026, 12, 5, 23, 55))
	if due[0].Start != lagos(2026, 11, 29, 0, 0) {
		t.Fatalf("weekly due at 23:55 %v", due[0].Start)
	}
	// Monthly: on 30 Nov at 23:55 November is due; at 23:54 October is.
	if d := Due(lagos(2026, 11, 30, 23, 55)); d[1].Start != lagos(2026, 11, 1, 0, 0) {
		t.Fatalf("monthly %v", d[1].Start)
	}
	if d := Due(lagos(2026, 11, 30, 23, 54)); d[1].Start != lagos(2026, 10, 1, 0, 0) {
		t.Fatalf("monthly before %v", d[1].Start)
	}
	// UTC input is handled: 22:55 UTC is 23:55 in Lagos.
	if d := Due(time.Date(2026, 12, 5, 22, 55, 0, 0, time.UTC)); d[0].Start != lagos(2026, 11, 29, 0, 0) {
		t.Fatalf("utc input %v", d[0].Start)
	}
}

func TestPreviousAcrossYear(t *testing.T) {
	p := MonthContaining(lagos(2027, 1, 15, 0, 0)).Previous()
	if p.Start != lagos(2026, 12, 1, 0, 0) {
		t.Fatalf("previous month %v", p.Start)
	}
	w := WeekContaining(lagos(2027, 1, 1, 0, 0)) // Friday
	if w.Label() != "Week of 27 Dec 2026 – 2 Jan 2027" {
		t.Fatalf("label %q", w.Label())
	}
}

func TestHighlights(t *testing.T) {
	d := Data{Period: PeriodInfo{Type: Weekly}}
	d.Sales = SalesSummary{Count: 12, Total: 4_500_000, Outstanding: 600_000}
	d.PreviousSales = SalesTotals{Count: 10, Total: 3_600_000}
	d.Days = []DayTotal{{Date: "2026-12-04", Total: 2_000_000}, {Date: "2026-12-01", Total: 500_000}}
	d.TopProducts = []ProductTotal{{Name: "Indomie carton", Total: 1_200_000}}
	d.Expenses = ExpenseSummary{Total: 1_000_000}
	d.Profit = ProfitEstimate{NetProfit: 900_000, CostCoveragePct: 100}
	d.Inventory.LowStock = []StockItem{{Name: "Rice"}}
	h := Highlights(d)
	joined := strings.Join(h, "\n")
	for _, want := range []string{
		"You made ₦45,000 from 12 sales this week. That is 25% more than last week.",
		"Your best day was Friday 4 December, with ₦20,000 in sales.",
		"Indomie carton was your best seller (₦12,000).",
		"Customers still owe ₦6,000",
		"estimated profit is ₦9,000",
		"1 product is running low",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
	if len(h) > 6 {
		t.Fatal("at most six highlights")
	}

	empty := Highlights(Data{Period: PeriodInfo{Type: Monthly}})
	if len(empty) != 1 || !strings.Contains(empty[0], "No sales were recorded this month") {
		t.Fatalf("empty %v", empty)
	}
}

func TestChangePctNoBaseline(t *testing.T) {
	if ChangePct(100, 0) != nil {
		t.Fatal("no comparison without a previous figure")
	}
	if v := ChangePct(50, 100); v == nil || *v != -50 {
		t.Fatal("halving is -50%")
	}
}

func TestNairaFormatting(t *testing.T) {
	for kobo, want := range map[int64]string{0: "₦0", 99: "₦0", 100_000: "₦1,000", 123_456_700: "₦1,234,567", -500_000: "-₦5,000"} {
		if got := naira(kobo); got != want {
			t.Errorf("naira(%d) = %s, want %s", kobo, got, want)
		}
	}
}
