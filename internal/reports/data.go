package reports

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Data is the stored content of a summary. Money is in kobo.
type Data struct {
	Version  int        `json:"version"`
	Business Business   `json:"business"`
	Period   PeriodInfo `json:"period"`

	Sales          SalesSummary     `json:"sales"`
	PreviousSales  SalesTotals      `json:"previous_sales"`
	PaymentMethods []MethodTotal    `json:"payment_methods"`
	Days           []DayTotal       `json:"days"`
	TopProducts    []ProductTotal   `json:"top_products"`
	TopCustomers   []CustomerTotal  `json:"top_customers"`
	Staff          []StaffTotal     `json:"staff"`
	Expenses       ExpenseSummary   `json:"expenses"`
	Profit         ProfitEstimate   `json:"profit"`
	Customers      CustomerSummary  `json:"customers"`
	Invoices       InvoiceSummary   `json:"invoices"`
	Debts          DebtSummary      `json:"debts"`
	Inventory      InventorySummary `json:"inventory"`
	Highlights     []string         `json:"highlights"`
}

type Business struct {
	Name    string  `json:"name"`
	LogoURL *string `json:"logo_url"`
}

type PeriodInfo struct {
	Type     string `json:"type"`
	Start    string `json:"start"` // YYYY-MM-DD
	End      string `json:"end"`   // YYYY-MM-DD, inclusive
	Label    string `json:"label"`
	Previous string `json:"previous"`  // label of the comparison period
	Final    bool   `json:"final"`     // the period has closed and the figures are final
	AsOf     string `json:"as_of"`     // RFC3339
	TimeZone string `json:"time_zone"` // Africa/Lagos
}

type SalesTotals struct {
	Count int64 `json:"count"`
	Total int64 `json:"total"`
}

type SalesSummary struct {
	Count          int64 `json:"count"`
	Total          int64 `json:"total"`       // value of sales made
	Collected      int64 `json:"collected"`   // paid on those sales so far
	Outstanding    int64 `json:"outstanding"` // still owed on those sales
	Average        int64 `json:"average"`
	CancelledCount int64 `json:"cancelled_count"`
}

type MethodTotal struct {
	Method string `json:"method"`
	Count  int64  `json:"count"`
	Total  int64  `json:"total"`
}

type DayTotal struct {
	Date  string `json:"date"` // YYYY-MM-DD
	Count int64  `json:"count"`
	Total int64  `json:"total"`
}

type ProductTotal struct {
	Name     string `json:"name"`
	Quantity int64  `json:"quantity"`
	Total    int64  `json:"total"`
}

type CustomerTotal struct {
	Name   string `json:"name"`
	Orders int64  `json:"orders"`
	Total  int64  `json:"total"`
}

type StaffTotal struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
	Total int64  `json:"total"`
}

type CategoryTotal struct {
	Category string `json:"category"`
	Total    int64  `json:"total"`
}

type ExpenseSummary struct {
	Total         int64           `json:"total"`
	Count         int64           `json:"count"`
	PreviousTotal int64           `json:"previous_total"`
	Categories    []CategoryTotal `json:"categories"`
}

// ProfitEstimate uses each product's current cost price, so it is an estimate.
type ProfitEstimate struct {
	CostOfGoods     int64 `json:"cost_of_goods"`
	GrossProfit     int64 `json:"gross_profit"`
	NetProfit       int64 `json:"net_profit"`
	CostCoveragePct int   `json:"cost_coverage_pct"` // share of sales value whose cost price is known
}

type CustomerSummary struct {
	New    int64 `json:"new"`
	Active int64 `json:"active"` // customers who bought in the period
}

type InvoiceSummary struct {
	IssuedCount      int64 `json:"issued_count"`
	IssuedTotal      int64 `json:"issued_total"`
	PaymentsReceived int64 `json:"payments_received"`
	Outstanding      int64 `json:"outstanding"` // all open invoices, at the end of the period
	OverdueCount     int64 `json:"overdue_count"`
}

type DebtSummary struct {
	OwedToYou    int64 `json:"owed_to_you"`
	YouOwe       int64 `json:"you_owe"`
	Collected    int64 `json:"collected"` // debt payments received in the period
	OverdueToYou int64 `json:"overdue_to_you"`
}

type StockItem struct {
	Name      string `json:"name"`
	Stock     int64  `json:"stock"`
	Threshold int64  `json:"threshold"`
}

type InventorySummary struct {
	LowStock   []StockItem `json:"low_stock"`
	OutOfStock int64       `json:"out_of_stock"`
}

// ChangePct is the percentage change from prev to cur, or nil when there is
// nothing to compare with.
func ChangePct(cur, prev int64) *int {
	if prev <= 0 {
		return nil
	}
	v := int(math.Round(float64(cur-prev) / float64(prev) * 100))
	return &v
}

func naira(kobo int64) string {
	n := kobo / 100
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-₦" + b.String()
	}
	return "₦" + b.String()
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Highlights turns the figures into a few plain sentences, most important first.
func Highlights(d Data) []string {
	unit := "week"
	if d.Period.Type == Monthly {
		unit = "month"
	}
	var out []string

	if d.Sales.Count == 0 {
		out = append(out, fmt.Sprintf("No sales were recorded this %s. Recording every sale keeps these summaries accurate.", unit))
	} else {
		line := fmt.Sprintf("You made %s from %s this %s.", naira(d.Sales.Total), plural(d.Sales.Count, "sale", "sales"), unit)
		if pct := ChangePct(d.Sales.Total, d.PreviousSales.Total); pct != nil {
			switch {
			case *pct > 0:
				line += fmt.Sprintf(" That is %d%% more than last %s.", *pct, unit)
			case *pct < 0:
				line += fmt.Sprintf(" That is %d%% less than last %s.", -*pct, unit)
			default:
				line += fmt.Sprintf(" The same as last %s.", unit)
			}
		}
		out = append(out, line)
	}

	if best := bestDay(d.Days); best != nil && d.Sales.Count > 1 {
		t, err := time.Parse("2006-01-02", best.Date)
		if err == nil {
			out = append(out, fmt.Sprintf("Your best day was %s, with %s in sales.", t.Format("Monday 2 January"), naira(best.Total)))
		}
	}
	if len(d.TopProducts) > 0 {
		p := d.TopProducts[0]
		out = append(out, fmt.Sprintf("%s was your best seller (%s).", p.Name, naira(p.Total)))
	}
	if d.Sales.Outstanding > 0 {
		out = append(out, fmt.Sprintf("Customers still owe %s on this %s's sales.", naira(d.Sales.Outstanding), unit))
	}
	if d.Expenses.Total > 0 && d.Profit.CostCoveragePct >= 80 {
		if d.Profit.NetProfit >= 0 {
			out = append(out, fmt.Sprintf("After expenses of %s, your estimated profit is %s.", naira(d.Expenses.Total), naira(d.Profit.NetProfit)))
		} else {
			out = append(out, fmt.Sprintf("Expenses of %s were more than your estimated gross profit, leaving an estimated loss of %s.", naira(d.Expenses.Total), naira(-d.Profit.NetProfit)))
		}
	}
	if d.Invoices.OverdueCount > 0 {
		out = append(out, fmt.Sprintf("%s overdue. Following up could bring in %s.", plural(d.Invoices.OverdueCount, "invoice is", "invoices are"), naira(d.Invoices.Outstanding)))
	}
	if n := len(d.Inventory.LowStock); n > 0 {
		out = append(out, fmt.Sprintf("%s running low. Restock soon so you do not miss sales.", plural(int64(n), "product is", "products are")))
	}
	if d.Customers.New > 0 {
		out = append(out, fmt.Sprintf("You gained %s.", plural(d.Customers.New, "new customer", "new customers")))
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

func bestDay(days []DayTotal) *DayTotal {
	var best *DayTotal
	for i := range days {
		if days[i].Total > 0 && (best == nil || days[i].Total > best.Total) {
			best = &days[i]
		}
	}
	return best
}
