package fees

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/platform"
)

// dueDateSQL computes the due date of bill month `period` for an agreement
// (same rule as DueDate).
const dueDateSQL = `make_date(extract(year FROM %[1]s)::int, extract(month FROM %[1]s)::int,
	least(a.due_day, extract(day FROM (%[1]s + interval '1 month - 1 day'))::int))`

// CreateBills makes the bills for the given months of one agreement. Months
// that already have a bill are left alone.
func CreateBills(tx *gorm.DB, agreementID uuid.UUID, months []time.Time) error {
	for _, m := range months {
		err := tx.Exec(`
			INSERT INTO fee_bills (business_id, agreement_id, customer_id, period, due_date, amount)
			SELECT a.business_id, a.id, a.customer_id, ?::date, `+fmt.Sprintf(dueDateSQL, "?::date")+`, a.amount
			  FROM fee_agreements a WHERE a.id = ?
			ON CONFLICT ON CONSTRAINT fee_bill_one_per_month DO NOTHING`,
			m.Format("2006-01-02"), m.Format("2006-01-02"), agreementID).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// RunDaily creates this month's bills for active agreements and sends the
// day's reminders. It is safe to run more than once a day.
func RunDaily(ctx context.Context, db *gorm.DB, now time.Time) {
	today := Today(now)
	month := MonthStart(today).Format("2006-01-02")
	res := db.WithContext(ctx).Exec(`
		INSERT INTO fee_bills (business_id, agreement_id, customer_id, period, due_date, amount)
		SELECT a.business_id, a.id, a.customer_id, ?::date, `+fmt.Sprintf(dueDateSQL, "?::date")+`, a.amount
		  FROM fee_agreements a
		 WHERE a.status = 'active' AND a.start_month <= ?::date AND (a.end_month IS NULL OR a.end_month >= ?::date)
		   AND EXISTS (SELECT 1 FROM customers c WHERE c.id = a.customer_id AND c.is_active) -- removed customers are not billed
		ON CONFLICT ON CONSTRAINT fee_bill_one_per_month DO NOTHING`, month, month, month, month)
	if res.Error != nil {
		log.Printf("[FEES] creating bills failed: %v", res.Error)
		return
	}
	if res.RowsAffected > 0 {
		log.Printf("[FEES] created %d bills for %s", res.RowsAffected, month)
	}

	var businesses []uuid.UUID
	if err := db.WithContext(ctx).Raw(`
		SELECT DISTINCT b.business_id FROM fee_bills b JOIN fee_agreements a ON a.id = b.agreement_id
		 WHERE b.status <> 'paid' AND a.status <> 'cancelled' AND (a.remind_owner OR a.remind_customer)
		   AND (b.last_reminded_on IS NULL OR b.last_reminded_on < ?::date)
		   AND b.due_date BETWEEN ?::date - 56 AND ?::date + 15`,
		today.Format("2006-01-02"), today.Format("2006-01-02"), today.Format("2006-01-02")).Scan(&businesses).Error; err != nil {
		log.Printf("[FEES] finding reminders failed: %v", err)
		return
	}
	for _, bid := range businesses {
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return remindBusiness(tx, bid, today) }); err != nil {
			log.Printf("[FEES] reminders for business %s failed: %v", bid, err)
		}
	}
}

type dueBill struct {
	ID             uuid.UUID
	Period         time.Time
	DueDate        time.Time
	Amount         int64
	AmountPaid     int64
	ServiceName    string
	RemindOwner    bool
	RemindCustomer bool
	DaysBefore     int
	CustomerName   string
	CustomerEmail  *string
	BusinessName   string
}

func naira(kobo int64) string {
	n := kobo / 100
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if k := kobo % 100; k != 0 {
		return fmt.Sprintf("₦%s.%02d", b.String(), k)
	}
	return "₦" + b.String()
}

func remindBusiness(tx *gorm.DB, bid uuid.UUID, today time.Time) error {
	day := today.Format("2006-01-02")
	var bills []dueBill
	// Lock the bills and read the balance now, so a payment recorded a moment
	// ago is reflected and a paid bill gets no reminder.
	if err := tx.Raw(`
		SELECT b.id, b.period, b.due_date, b.amount, b.amount_paid, a.service_name, a.remind_owner, a.remind_customer,
		       a.remind_days_before AS days_before, trim(c.first_name || ' ' || c.last_name) AS customer_name,
		       nullif(btrim(c.email), '') AS customer_email, bz.name AS business_name
		  FROM fee_bills b
		  JOIN fee_agreements a ON a.id = b.agreement_id
		  JOIN customers c ON c.id = b.customer_id
		  JOIN businesses bz ON bz.id = b.business_id
		 WHERE b.business_id = ? AND b.status <> 'paid' AND a.status <> 'cancelled'
		   AND (b.last_reminded_on IS NULL OR b.last_reminded_on < ?::date)
		 ORDER BY b.due_date, customer_name
		 FOR UPDATE OF b`, bid, day).Scan(&bills).Error; err != nil {
		return err
	}
	var upcoming, dueToday, overdue []string
	var reminded []uuid.UUID
	for _, b := range bills {
		kind := ReminderFor(today, b.DueDate, b.DaysBefore)
		if kind == "" {
			continue
		}
		left := b.Amount - b.AmountPaid
		month := b.Period.Format("January 2006")
		line := fmt.Sprintf("%s — %s, %s: %s outstanding (due %s)", b.CustomerName, b.ServiceName, month, naira(left), b.DueDate.Format("2 Jan"))
		sent := false
		if b.RemindOwner {
			switch kind {
			case Upcoming:
				upcoming = append(upcoming, line)
			case DueToday:
				dueToday = append(dueToday, line)
			default:
				overdue = append(overdue, line)
			}
			sent = true
		}
		if b.RemindCustomer && b.CustomerEmail != nil {
			subject := fmt.Sprintf("%s: %s for %s", b.BusinessName, b.ServiceName, month)
			lead := fmt.Sprintf("This is a reminder that %s for %s is due on %s.", naira(left), b.ServiceName, b.DueDate.Format("2 January 2006"))
			if kind == Overdue {
				lead = fmt.Sprintf("Our records show %s still outstanding for %s, which was due on %s.", naira(left), b.ServiceName, b.DueDate.Format("2 January 2006"))
			}
			paras := []string{fmt.Sprintf("Hello %s,", b.CustomerName), lead}
			if b.AmountPaid > 0 {
				paras = append(paras, fmt.Sprintf("Thank you for the %s already paid.", naira(b.AmountPaid)))
			}
			paras = append(paras, "If you have already paid, please ignore this message.", b.BusinessName)
			if _, err := platform.Notify(tx, fmt.Sprintf("feebill:%s:%s", b.ID, day), nil, *b.CustomerEmail, subject, paras); err != nil {
				return err
			}
			sent = true
		}
		if sent {
			reminded = append(reminded, b.ID)
		}
	}
	if len(upcoming)+len(dueToday)+len(overdue) > 0 {
		var paras []string
		add := func(title string, lines []string) {
			if len(lines) > 0 {
				paras = append(paras, title)
				paras = append(paras, lines...)
			}
		}
		add("Overdue:", overdue)
		add("Due today:", dueToday)
		add("Coming up:", upcoming)
		paras = append(paras, "Record payments under Monthly fees. Reminders stop once a bill is fully paid.")
		n := len(upcoming) + len(dueToday) + len(overdue)
		subject := fmt.Sprintf("Monthly fees: %d %s need attention", n, map[bool]string{true: "bill", false: "bills"}[n == 1])
		var owners []struct {
			ID    uuid.UUID
			Email string
		}
		if err := tx.Raw(`SELECT u.id, u.email FROM business_users bu JOIN users u ON u.id = bu.user_id
			WHERE bu.business_id = ? AND bu.role = 'owner' AND bu.is_active AND u.is_active`, bid).Scan(&owners).Error; err != nil {
			return err
		}
		for _, o := range owners {
			id := o.ID
			if _, err := platform.Notify(tx, fmt.Sprintf("fees:%s:%s:%s", bid, day, o.ID), &id, o.Email, subject, paras); err != nil {
				return err
			}
		}
	}
	if len(reminded) > 0 {
		return tx.Exec(`UPDATE fee_bills SET last_reminded_on = ?::date, reminders_sent = reminders_sent + 1, updated_at = now()
			WHERE id IN ?`, day, reminded).Error
	}
	return nil
}
