package reports

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Timestamps in the business tables are stored as UTC without a time zone,
// so period boundaries are converted to UTC before querying. Every query is
// scoped by business_id and uses the (business_id, date) indexes added in
// migration 000027.

const notCancelled = "status <> 'cancelled'"

// Build computes the summary for one business and period.
func Build(ctx context.Context, db *gorm.DB, businessID uuid.UUID, p Period, now time.Time) (Data, error) {
	db = db.WithContext(ctx)
	s, e := p.Start.UTC(), p.End.UTC()
	prev := p.Previous()
	ps, pe := prev.Start.UTC(), prev.End.UTC()

	d := Data{
		Version: 1,
		Period: PeriodInfo{
			Type: p.Type, Start: p.Start.Format("2006-01-02"), End: p.LastDay().Format("2006-01-02"),
			Label: p.Label(), Previous: prev.Label(), Final: !now.Before(p.End),
			AsOf: now.UTC().Format(time.RFC3339), TimeZone: "Africa/Lagos",
		},
		PaymentMethods: []MethodTotal{}, Days: []DayTotal{}, TopProducts: []ProductTotal{},
		TopCustomers: []CustomerTotal{}, Staff: []StaffTotal{}, Highlights: []string{},
	}
	d.Expenses.Categories = []CategoryTotal{}
	d.Inventory.LowStock = []StockItem{}

	run := func(dest any, sql string, args ...any) error { return db.Raw(sql, args...).Scan(dest).Error }

	if err := run(&d.Business, `SELECT name, logo_url FROM businesses WHERE id = ?`, businessID); err != nil {
		return d, err
	}

	// Sales made in the period.
	if err := run(&d.Sales, `
		SELECT count(*) FILTER (WHERE status <> 'cancelled')                        AS count,
		       coalesce(sum(total_amount) FILTER (WHERE status <> 'cancelled'), 0)  AS total,
		       coalesce(sum(amount_paid)  FILTER (WHERE status <> 'cancelled'), 0)  AS collected,
		       coalesce(sum(balance_due)  FILTER (WHERE status <> 'cancelled'), 0)  AS outstanding,
		       count(*) FILTER (WHERE status = 'cancelled')                         AS cancelled_count
		  FROM sales WHERE business_id = ? AND created_at >= ? AND created_at < ?`, businessID, s, e); err != nil {
		return d, err
	}
	if d.Sales.Count > 0 {
		d.Sales.Average = d.Sales.Total / d.Sales.Count
	}
	if err := run(&d.PreviousSales, `
		SELECT count(*) AS count, coalesce(sum(total_amount), 0) AS total
		  FROM sales WHERE business_id = ? AND created_at >= ? AND created_at < ? AND `+notCancelled, businessID, ps, pe); err != nil {
		return d, err
	}
	if err := run(&d.PaymentMethods, `
		SELECT coalesce(nullif(payment_method, ''), 'other') AS method, count(*) AS count, coalesce(sum(total_amount), 0) AS total
		  FROM sales WHERE business_id = ? AND created_at >= ? AND created_at < ? AND `+notCancelled+`
		 GROUP BY 1 ORDER BY total DESC`, businessID, s, e); err != nil {
		return d, err
	}

	// One row per day, including days with no sales, so charts are honest.
	var days []DayTotal
	if err := run(&days, `
		SELECT to_char((created_at + interval '1 hour')::date, 'YYYY-MM-DD') AS date,
		       count(*) AS count, coalesce(sum(total_amount), 0) AS total
		  FROM sales WHERE business_id = ? AND created_at >= ? AND created_at < ? AND `+notCancelled+`
		 GROUP BY 1`, businessID, s, e); err != nil {
		return d, err
	}
	byDate := map[string]DayTotal{}
	for _, x := range days {
		byDate[x.Date] = x
	}
	for day := p.Start; day.Before(p.End); day = day.AddDate(0, 0, 1) {
		key := day.Format("2006-01-02")
		if x, ok := byDate[key]; ok {
			d.Days = append(d.Days, x)
		} else {
			d.Days = append(d.Days, DayTotal{Date: key})
		}
	}

	if err := run(&d.TopProducts, `
		SELECT si.product_name AS name, coalesce(sum(si.quantity), 0) AS quantity, coalesce(sum(si.total_price), 0) AS total
		  FROM sale_items si JOIN sales sa ON sa.id = si.sale_id
		 WHERE sa.business_id = ? AND sa.created_at >= ? AND sa.created_at < ? AND sa.status <> 'cancelled'
		 GROUP BY si.product_name ORDER BY total DESC LIMIT 5`, businessID, s, e); err != nil {
		return d, err
	}
	if err := run(&d.TopCustomers, `
		SELECT trim(coalesce(c.first_name, '') || ' ' || coalesce(c.last_name, '')) AS name,
		       count(*) AS orders, coalesce(sum(sa.total_amount), 0) AS total
		  FROM sales sa JOIN customers c ON c.id = sa.customer_id AND c.business_id = sa.business_id
		 WHERE sa.business_id = ? AND sa.created_at >= ? AND sa.created_at < ? AND sa.status <> 'cancelled'
		 GROUP BY c.id, c.first_name, c.last_name ORDER BY total DESC LIMIT 5`, businessID, s, e); err != nil {
		return d, err
	}
	var staff []StaffTotal
	if err := run(&staff, `
		SELECT coalesce(nullif(trim(coalesce(u.first_name, '') || ' ' || coalesce(u.last_name, '')), ''), nullif(sa.staff_name, ''), 'Unknown') AS name,
		       count(*) AS count, coalesce(sum(sa.total_amount), 0) AS total
		  FROM sales sa LEFT JOIN users u ON u.id = sa.recorded_by
		 WHERE sa.business_id = ? AND sa.created_at >= ? AND sa.created_at < ? AND sa.status <> 'cancelled'
		 GROUP BY 1 ORDER BY total DESC LIMIT 5`, businessID, s, e); err != nil {
		return d, err
	}
	if len(staff) > 1 { // only worth showing when more than one person sells
		d.Staff = staff
	}

	// Expenses.
	if err := run(&d.Expenses, `
		SELECT coalesce(sum(amount), 0) AS total, count(*) AS count
		  FROM expenses WHERE business_id = ? AND expense_date >= ? AND expense_date < ?`, businessID, s, e); err != nil {
		return d, err
	}
	var prevExp struct{ Total int64 }
	if err := run(&prevExp, `SELECT coalesce(sum(amount), 0) AS total FROM expenses WHERE business_id = ? AND expense_date >= ? AND expense_date < ?`, businessID, ps, pe); err != nil {
		return d, err
	}
	d.Expenses.PreviousTotal = prevExp.Total
	var cats []CategoryTotal
	if err := run(&cats, `
		SELECT coalesce(nullif(category, ''), 'Other') AS category, coalesce(sum(amount), 0) AS total
		  FROM expenses WHERE business_id = ? AND expense_date >= ? AND expense_date < ?
		 GROUP BY 1 ORDER BY total DESC LIMIT 5`, businessID, s, e); err != nil {
		return d, err
	}
	if cats != nil {
		d.Expenses.Categories = cats
	}

	// Estimated cost of goods, using current product cost prices.
	var cogs struct {
		Cost       int64
		CostedSale int64
	}
	if err := run(&cogs, `
		SELECT coalesce(sum(si.quantity::bigint * p.cost_price), 0) AS cost,
		       coalesce(sum(si.total_price), 0)                     AS costed_sale
		  FROM sale_items si
		  JOIN sales sa ON sa.id = si.sale_id
		  JOIN products p ON p.id = si.product_id AND p.business_id = sa.business_id
		 WHERE sa.business_id = ? AND sa.created_at >= ? AND sa.created_at < ? AND sa.status <> 'cancelled'
		   AND p.cost_price > 0`, businessID, s, e); err != nil {
		return d, err
	}
	d.Profit.CostOfGoods = cogs.Cost
	d.Profit.GrossProfit = d.Sales.Total - cogs.Cost
	d.Profit.NetProfit = d.Profit.GrossProfit - d.Expenses.Total
	if d.Sales.Total > 0 {
		pct := cogs.CostedSale * 100 / d.Sales.Total
		if pct > 100 {
			pct = 100
		}
		d.Profit.CostCoveragePct = int(pct)
	}

	// Customers.
	if err := run(&d.Customers, `
		SELECT (SELECT count(*) FROM customers WHERE business_id = ? AND created_at >= ? AND created_at < ?) AS new,
		       (SELECT count(DISTINCT customer_id) FROM sales WHERE business_id = ? AND created_at >= ? AND created_at < ?
		           AND customer_id IS NOT NULL AND `+notCancelled+`) AS active`,
		businessID, s, e, businessID, s, e); err != nil {
		return d, err
	}

	// Invoices: issued in the period; open balances as at the end of it.
	if err := run(&d.Invoices, `
		SELECT count(*) FILTER (WHERE issue_date >= ? AND issue_date < ? AND status NOT IN ('cancelled', 'draft')) AS issued_count,
		       coalesce(sum(total_amount) FILTER (WHERE issue_date >= ? AND issue_date < ? AND status NOT IN ('cancelled', 'draft')), 0) AS issued_total,
		       coalesce(sum(balance_due) FILTER (WHERE status IN ('sent', 'partial', 'overdue')), 0) AS outstanding,
		       count(*) FILTER (WHERE status IN ('sent', 'partial', 'overdue') AND balance_due > 0 AND due_date < ?) AS overdue_count
		  FROM invoices WHERE business_id = ? AND superseded_by_invoice_id IS NULL`,
		s, e, s, e, e, businessID); err != nil {
		return d, err
	}
	var invPaid struct{ Total int64 }
	if err := run(&invPaid, `
		SELECT coalesce(sum(amount), 0) AS total FROM payments
		 WHERE business_id = ? AND source_type = 'invoice' AND status = 'successful' AND paid_at >= ? AND paid_at < ?`, businessID, s, e); err != nil {
		return d, err
	}
	d.Invoices.PaymentsReceived = invPaid.Total

	// Debts.
	if err := run(&d.Debts, `
		SELECT coalesce(sum(amount_due) FILTER (WHERE direction = 'receivable' AND status <> 'settled'), 0) AS owed_to_you,
		       coalesce(sum(amount_due) FILTER (WHERE direction = 'payable' AND status <> 'settled'), 0)    AS you_owe,
		       coalesce(sum(amount_due) FILTER (WHERE direction = 'receivable' AND status <> 'settled' AND due_date < ?), 0) AS overdue_to_you
		  FROM debts WHERE business_id = ?`, e, businessID); err != nil {
		return d, err
	}
	var debtPaid struct{ Total int64 }
	if err := run(&debtPaid, `
		SELECT coalesce(sum(pm.amount), 0) AS total
		  FROM payments pm JOIN debts dt ON dt.id = pm.source_id AND dt.business_id = pm.business_id
		 WHERE pm.business_id = ? AND pm.source_type = 'debt' AND pm.status = 'successful'
		   AND dt.direction = 'receivable' AND pm.paid_at >= ? AND pm.paid_at < ?`, businessID, s, e); err != nil {
		return d, err
	}
	d.Debts.Collected = debtPaid.Total

	// Stock that needs attention now.
	var low []StockItem
	if err := run(&low, `
		SELECT name, stock_quantity AS stock, low_stock_threshold AS threshold
		  FROM products
		 WHERE business_id = ? AND is_active AND track_inventory AND stock_quantity <= low_stock_threshold
		 ORDER BY stock_quantity ASC, name LIMIT 10`, businessID); err != nil {
		return d, err
	}
	if low != nil {
		d.Inventory.LowStock = low
	}
	var oos struct{ N int64 }
	if err := run(&oos, `SELECT count(*) AS n FROM products WHERE business_id = ? AND is_active AND track_inventory AND stock_quantity <= 0`, businessID); err != nil {
		return d, err
	}
	d.Inventory.OutOfStock = oos.N

	d.Highlights = Highlights(d)
	normalise(&d)
	return d, nil
}

// normalise makes empty lists encode as [] rather than null.
func normalise(d *Data) {
	if d.PaymentMethods == nil {
		d.PaymentMethods = []MethodTotal{}
	}
	if d.Days == nil {
		d.Days = []DayTotal{}
	}
	if d.TopProducts == nil {
		d.TopProducts = []ProductTotal{}
	}
	if d.TopCustomers == nil {
		d.TopCustomers = []CustomerTotal{}
	}
	if d.Staff == nil {
		d.Staff = []StaffTotal{}
	}
	if d.Expenses.Categories == nil {
		d.Expenses.Categories = []CategoryTotal{}
	}
	if d.Inventory.LowStock == nil {
		d.Inventory.LowStock = []StockItem{}
	}
	if d.Highlights == nil {
		d.Highlights = []string{}
	}
}
