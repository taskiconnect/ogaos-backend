// Package fees serves monthly customer fees: agreements, the monthly bills
// they create, payments recorded against those bills, and a period summary.
package fees

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/api/response"
	feerules "ogaos-backend/internal/fees"
	"ogaos-backend/internal/pkg/requestdb"
	"ogaos-backend/internal/pkg/usererr"
)

type Handler struct{ db *gorm.DB }

func NewHandler(db *gorm.DB) *Handler { return &Handler{db: db} }

func ids(c *gin.Context) (business, user uuid.UUID) {
	b, _ := c.Get(middleware.ContextKeyBusinessID)
	u, _ := c.Get(middleware.ContextKeyUserID)
	business, _ = b.(uuid.UUID)
	user, _ = u.(uuid.UUID)
	return
}

func (h *Handler) tx(c *gin.Context) *gorm.DB { return requestdb.Get(c, h.db) }
func fail(c *gin.Context, err error) {
	response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
}
func today() time.Time { return feerules.Today(time.Now()) }

func parseMonth(s string) (time.Time, error) { return time.Parse("2006-01", strings.TrimSpace(s)) }

// ── Agreements ────────────────────────────────────────────────────────────

type Agreement struct {
	ID               uuid.UUID  `json:"id"`
	CustomerID       uuid.UUID  `json:"customer_id"`
	CustomerName     string     `json:"customer_name"`
	CustomerPhone    *string    `json:"customer_phone"`
	CustomerEmail    *string    `json:"customer_email"`
	ServiceName      string     `json:"service_name"`
	Amount           int64      `json:"amount"`
	DueDay           int        `json:"due_day"`
	StartMonth       string     `json:"start_month"`
	EndMonth         *string    `json:"end_month"`
	Status           string     `json:"status"`
	RemindOwner      bool       `json:"remind_owner"`
	RemindDaysBefore int        `json:"remind_days_before"`
	RemindCustomer   bool       `json:"remind_customer"`
	Notes            *string    `json:"notes"`
	Outstanding      int64      `json:"outstanding"`
	OverdueBills     int        `json:"overdue_bills"`
	CreatedAt        time.Time  `json:"created_at"`
	CancelledAt      *time.Time `json:"cancelled_at"`
}

const agreementSelect = `
	a.id, a.customer_id, trim(c.first_name || ' ' || c.last_name) AS customer_name, c.phone_number AS customer_phone,
	nullif(btrim(c.email), '') AS customer_email, a.service_name, a.amount, a.due_day,
	to_char(a.start_month, 'YYYY-MM') AS start_month, to_char(a.end_month, 'YYYY-MM') AS end_month, a.status,
	a.remind_owner, a.remind_days_before, a.remind_customer, a.notes, a.created_at, a.cancelled_at,
	coalesce((SELECT sum(b.amount - b.amount_paid) FROM fee_bills b WHERE b.agreement_id = a.id), 0) AS outstanding,
	(SELECT count(*) FROM fee_bills b WHERE b.agreement_id = a.id AND b.status <> 'paid' AND b.due_date < ?::date) AS overdue_bills`

const agreementFrom = `fee_agreements a JOIN customers c ON c.id = a.customer_id`

func (h *Handler) agreement(db *gorm.DB, bid, id uuid.UUID) (*Agreement, error) {
	var rows []Agreement
	if err := db.Table(agreementFrom).Select(agreementSelect, today().Format("2006-01-02")).
		Where("a.business_id = ? AND a.id = ?", bid, id).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &rows[0], nil
}

// GET /fees/agreements?status=&customer_id=
func (h *Handler) ListAgreements(c *gin.Context) {
	bid, _ := ids(c)
	q := h.tx(c).Table(agreementFrom).Select(agreementSelect, today().Format("2006-01-02")).Where("a.business_id = ?", bid)
	if s := c.Query("status"); s != "" {
		q = q.Where("a.status = ?", s)
	}
	if v := c.Query("customer_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			response.Err(c, usererr.Field("customer_id", "Choose a customer from the list.", err))
			return
		}
		q = q.Where("a.customer_id = ?", id)
	}
	var rows []Agreement
	if err := q.Order("a.status = 'cancelled', customer_name, a.service_name").Limit(1000).Scan(&rows).Error; err != nil {
		fail(c, err)
		return
	}
	response.OK(c, rows)
}

type agreementInput struct {
	CustomerID       uuid.UUID `json:"customer_id"`
	ServiceName      *string   `json:"service_name"`
	Amount           *int64    `json:"amount"` // kobo
	DueDay           *int      `json:"due_day"`
	StartMonth       string    `json:"start_month"` // YYYY-MM
	EndMonth         *string   `json:"end_month"`   // YYYY-MM or "" to clear
	Status           *string   `json:"status"`
	RemindOwner      *bool     `json:"remind_owner"`
	RemindDaysBefore *int      `json:"remind_days_before"`
	RemindCustomer   *bool     `json:"remind_customer"`
	Notes            *string   `json:"notes"`
}

func validateCommon(in agreementInput) error {
	if in.ServiceName != nil && (len(strings.TrimSpace(*in.ServiceName)) == 0 || len(*in.ServiceName) > 160) {
		return usererr.Field("service_name", "Enter what the fee is for, up to 160 characters.", nil)
	}
	if in.Amount != nil && (*in.Amount < 100 || *in.Amount > 100_000_000_00) {
		return usererr.Field("amount", "Enter a monthly amount between ₦1 and ₦100,000,000.", nil)
	}
	if in.DueDay != nil && (*in.DueDay < 1 || *in.DueDay > 31) {
		return usererr.Field("due_day", "Choose a due day from 1 to 31.", nil)
	}
	if in.RemindDaysBefore != nil && (*in.RemindDaysBefore < 0 || *in.RemindDaysBefore > 15) {
		return usererr.Field("remind_days_before", "Remind between 0 and 15 days before the due date.", nil)
	}
	return nil
}

// POST /fees/agreements (owner)
func (h *Handler) CreateAgreement(c *gin.Context) {
	bid, uid := ids(c)
	var in agreementInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if in.ServiceName == nil || in.Amount == nil || in.DueDay == nil {
		response.Err(c, usererr.WithMessage(usererr.CodeValidationFailed, "Enter the service, monthly amount and due day.", nil))
		return
	}
	if err := validateCommon(in); err != nil {
		response.Err(c, err)
		return
	}
	start, err := parseMonth(in.StartMonth)
	if err != nil {
		response.Err(c, usererr.Field("start_month", "Choose the first month to bill.", err))
		return
	}
	if start.Before(feerules.MonthStart(today()).AddDate(-1, 0, 0)) {
		response.Err(c, usererr.Field("start_month", "The first month can be at most 12 months ago.", nil))
		return
	}
	var end *time.Time
	if in.EndMonth != nil && *in.EndMonth != "" {
		e, err := parseMonth(*in.EndMonth)
		if err != nil || e.Before(start) {
			response.Err(c, usererr.Field("end_month", "The last month must be on or after the first month.", err))
			return
		}
		end = &e
	}
	db := h.tx(c)
	var customer int64
	if err := db.Table("customers").Where("id = ? AND business_id = ? AND is_active", in.CustomerID, bid).Count(&customer).Error; err != nil {
		fail(c, err)
		return
	}
	if customer == 0 {
		response.Err(c, usererr.Field("customer_id", "Choose a customer of this business.", nil))
		return
	}
	remindOwner, remindCustomer, days := true, false, 3
	if in.RemindOwner != nil {
		remindOwner = *in.RemindOwner
	}
	if in.RemindCustomer != nil {
		remindCustomer = *in.RemindCustomer
	}
	if in.RemindDaysBefore != nil {
		days = *in.RemindDaysBefore
	}
	// gorm cannot scan a single UUID column into a bare uuid.UUID (it is an
	// array type), so the new ID is read through a struct.
	var ret struct{ ID uuid.UUID }
	var id uuid.UUID
	err = db.Raw(`
		INSERT INTO fee_agreements (business_id, customer_id, service_name, amount, due_day, start_month, end_month,
		       remind_owner, remind_days_before, remind_customer, notes, created_by)
		VALUES (?, ?, ?, ?, ?, ?::date, ?::date, ?, ?, ?, ?, ?) RETURNING id`,
		bid, in.CustomerID, strings.TrimSpace(*in.ServiceName), *in.Amount, *in.DueDay, start.Format("2006-01-02"), end,
		remindOwner, days, remindCustomer, in.Notes, uid).Scan(&ret).Error
	if err != nil {
		fail(c, err)
		return
	}
	id = ret.ID
	// Bills from the first month up to this month are created now; later
	// months are created by the daily job.
	if err := feerules.CreateBills(db, id, feerules.BillMonths(start, end, today())); err != nil {
		fail(c, err)
		return
	}
	a, err := h.agreement(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 201, "Monthly fee set up.", a)
}

// GET /fees/agreements/:id — with its bills.
func (h *Handler) GetAgreement(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	a, err := h.agreement(h.tx(c), bid, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This monthly fee was not found.", err))
		return
	} else if err != nil {
		fail(c, err)
		return
	}
	bills, err := h.bills(h.tx(c).Where("b.agreement_id = ?", id), bid, 500)
	if err != nil {
		fail(c, err)
		return
	}
	response.OK(c, gin.H{"agreement": a, "bills": bills})
}

// PATCH /fees/agreements/:id (owner). Amount and due-day changes apply to
// bills created from now on; existing bills keep what was agreed for them.
func (h *Handler) UpdateAgreement(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	var in agreementInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if err := validateCommon(in); err != nil {
		response.Err(c, err)
		return
	}
	db := h.tx(c)
	var cur struct {
		Status     string
		StartMonth time.Time
	}
	if err := db.Raw("SELECT status, start_month FROM fee_agreements WHERE id = ? AND business_id = ? FOR UPDATE", id, bid).Scan(&cur).Error; err != nil {
		fail(c, err)
		return
	}
	if cur.Status == "" {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This monthly fee was not found.", nil))
		return
	}
	if cur.Status == "cancelled" {
		response.Err(c, usererr.WithMessage(usererr.CodeConflict, "This monthly fee was cancelled and cannot be changed. Set up a new one instead.", nil))
		return
	}
	set := map[string]any{"updated_at": time.Now()}
	if in.ServiceName != nil {
		set["service_name"] = strings.TrimSpace(*in.ServiceName)
	}
	if in.Amount != nil {
		set["amount"] = *in.Amount
	}
	if in.DueDay != nil {
		set["due_day"] = *in.DueDay
	}
	if in.RemindOwner != nil {
		set["remind_owner"] = *in.RemindOwner
	}
	if in.RemindCustomer != nil {
		set["remind_customer"] = *in.RemindCustomer
	}
	if in.RemindDaysBefore != nil {
		set["remind_days_before"] = *in.RemindDaysBefore
	}
	if in.Notes != nil {
		set["notes"] = strings.TrimSpace(*in.Notes)
	}
	if in.EndMonth != nil {
		if *in.EndMonth == "" {
			set["end_month"] = nil
		} else {
			e, err := parseMonth(*in.EndMonth)
			if err != nil || e.Before(cur.StartMonth) {
				response.Err(c, usererr.Field("end_month", "The last month must be on or after the first month.", err))
				return
			}
			set["end_month"] = e.Format("2006-01-02")
		}
	}
	resumed := false
	if in.Status != nil && *in.Status != cur.Status {
		switch *in.Status {
		case "paused":
		case "active":
			resumed = true
		case "cancelled":
			set["cancelled_at"] = time.Now()
		default:
			response.Err(c, usererr.Field("status", "Choose active, paused or cancelled.", nil))
			return
		}
		set["status"] = *in.Status
	}
	if err := db.Table("fee_agreements").Where("id = ? AND business_id = ?", id, bid).Updates(set).Error; err != nil {
		fail(c, err)
		return
	}
	if resumed { // bill the current month straight away; paused months are not billed
		var a struct {
			StartMonth time.Time
			EndMonth   *time.Time
		}
		if err := db.Raw("SELECT start_month, end_month FROM fee_agreements WHERE id = ?", id).Scan(&a).Error; err != nil {
			fail(c, err)
			return
		}
		if m := feerules.MonthStart(today()); !m.Before(a.StartMonth) && (a.EndMonth == nil || !m.After(*a.EndMonth)) {
			if err := feerules.CreateBills(db, id, []time.Time{m}); err != nil {
				fail(c, err)
				return
			}
		}
	}
	a, err := h.agreement(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	msg := "Monthly fee updated. Changes apply to bills from the next month."
	switch {
	case in.Status != nil && *in.Status == "paused" && cur.Status != "paused":
		msg = "Monthly fee paused. No new bills will be created until you resume it."
	case resumed:
		msg = "Monthly fee resumed."
	case in.Status != nil && *in.Status == "cancelled":
		msg = "Monthly fee cancelled. Existing unpaid bills are still shown as owed."
	}
	response.Success(c, 200, msg, a)
}

// ── Bills ─────────────────────────────────────────────────────────────────

type Bill struct {
	ID             uuid.UUID `json:"id"`
	AgreementID    uuid.UUID `json:"agreement_id"`
	CustomerID     uuid.UUID `json:"customer_id"`
	CustomerName   string    `json:"customer_name"`
	CustomerPhone  *string   `json:"customer_phone"`
	ServiceName    string    `json:"service_name"`
	Period         string    `json:"period"` // YYYY-MM
	DueDate        string    `json:"due_date"`
	Amount         int64     `json:"amount"`
	AmountPaid     int64     `json:"amount_paid"`
	Outstanding    int64     `json:"outstanding"`
	Status         string    `json:"status"` // paid | part_paid | open | overdue
	Overdue        bool      `json:"overdue"`
	RemindersSent  int       `json:"reminders_sent"`
	LastRemindedOn *string   `json:"last_reminded_on"`
}

func (h *Handler) bills(q *gorm.DB, bid uuid.UUID, limit int) ([]Bill, error) {
	var rows []Bill
	err := q.Table("fee_bills b JOIN fee_agreements a ON a.id = b.agreement_id JOIN customers c ON c.id = b.customer_id").
		Select(`b.id, b.agreement_id, b.customer_id, trim(c.first_name || ' ' || c.last_name) AS customer_name,
			c.phone_number AS customer_phone, a.service_name, to_char(b.period, 'YYYY-MM') AS period,
			b.due_date::text AS due_date, b.amount, b.amount_paid, b.amount - b.amount_paid AS outstanding,
			b.status, b.reminders_sent, b.last_reminded_on::text AS last_reminded_on`).
		Where("b.business_id = ?", bid).Order("b.period DESC, b.due_date, customer_name").Limit(limit).Scan(&rows).Error
	t := today()
	for i := range rows {
		due, _ := time.Parse("2006-01-02", rows[i].DueDate)
		if rows[i].Status != "paid" && feerules.IsOverdue(t, due) {
			rows[i].Overdue = true
			rows[i].Status = "overdue"
		}
	}
	return rows, err
}

// GET /fees/bills?period=YYYY-MM&status=paid|part_paid|open|overdue|unpaid&customer_id=
func (h *Handler) ListBills(c *gin.Context) {
	bid, _ := ids(c)
	q := h.tx(c)
	if p := c.Query("period"); p != "" {
		m, err := parseMonth(p)
		if err != nil {
			response.Err(c, usererr.Field("period", "Choose a month.", err))
			return
		}
		q = q.Where("b.period = ?::date", m.Format("2006-01-02"))
	}
	t := today().Format("2006-01-02")
	switch c.Query("status") {
	case "":
	case "paid":
		q = q.Where("b.status = 'paid'")
	case "part_paid":
		q = q.Where("b.status = 'part_paid'")
	case "open":
		q = q.Where("b.status <> 'paid' AND b.due_date >= ?::date", t)
	case "overdue":
		q = q.Where("b.status <> 'paid' AND b.due_date < ?::date", t)
	case "unpaid":
		q = q.Where("b.status <> 'paid'")
	default:
		response.Err(c, usererr.Field("status", "Unknown status filter.", nil))
		return
	}
	if v := c.Query("customer_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			response.Err(c, usererr.Field("customer_id", "Choose a customer from the list.", err))
			return
		}
		q = q.Where("b.customer_id = ?", id)
	}
	rows, err := h.bills(q, bid, 2000)
	if err != nil {
		fail(c, err)
		return
	}
	response.OK(c, rows)
}

type Payment struct {
	ID         uuid.UUID  `json:"id"`
	Amount     int64      `json:"amount"`
	Method     string     `json:"method"`
	Reference  *string    `json:"reference"`
	PaidOn     string     `json:"paid_on"`
	Note       *string    `json:"note"`
	ReversesID *uuid.UUID `json:"reverses_id"`
	Reversed   bool       `json:"reversed"`
	RecordedBy string     `json:"recorded_by"`
	CreatedAt  time.Time  `json:"created_at"`
}

func (h *Handler) bill(db *gorm.DB, bid, id uuid.UUID) (*Bill, []Payment, error) {
	rows, err := h.bills(db.Where("b.id = ?", id), bid, 1)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, gorm.ErrRecordNotFound
	}
	var pays []Payment
	err = db.Raw(`
		SELECT p.id, p.amount, p.method, p.reference, p.paid_on::text AS paid_on, p.note, p.reverses_id,
		       EXISTS (SELECT 1 FROM fee_payments r WHERE r.reverses_id = p.id) AS reversed,
		       coalesce(trim(u.first_name || ' ' || u.last_name), 'Removed user') AS recorded_by, p.created_at
		  FROM fee_payments p LEFT JOIN users u ON u.id = p.recorded_by
		 WHERE p.bill_id = ? AND p.business_id = ? ORDER BY p.created_at`, id, bid).Scan(&pays).Error
	return &rows[0], pays, err
}

// GET /fees/bills/:id — with payments.
func (h *Handler) GetBill(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	b, pays, err := h.bill(h.tx(c), bid, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This bill was not found.", err))
		return
	} else if err != nil {
		fail(c, err)
		return
	}
	response.OK(c, gin.H{"bill": b, "payments": pays})
}

var methods = map[string]bool{"cash": true, "transfer": true, "pos": true, "card": true, "other": true}

type paymentInput struct {
	Amount    int64  `json:"amount"` // kobo
	Method    string `json:"method"`
	Reference string `json:"reference" binding:"max=120"`
	PaidOn    string `json:"paid_on"` // YYYY-MM-DD, default today
	Note      string `json:"note" binding:"max=500"`
	Reason    string `json:"reason" binding:"max=500"` // reversals
}

// POST /fees/bills/:id/payments — record a cash or bank payment.
func (h *Handler) RecordPayment(c *gin.Context) {
	bid, uid := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	var in paymentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if !methods[in.Method] {
		response.Err(c, usererr.Field("method", "Choose how they paid.", nil))
		return
	}
	paidOn := today()
	if in.PaidOn != "" {
		if paidOn, err = time.Parse("2006-01-02", in.PaidOn); err != nil || paidOn.After(today()) {
			response.Err(c, usererr.Field("paid_on", "Choose the payment date (not in the future).", err))
			return
		}
	}
	db := h.tx(c)
	var cur struct {
		Amount, AmountPaid int64
		Found              bool
	}
	if err := db.Raw("SELECT amount, amount_paid, true AS found FROM fee_bills WHERE id = ? AND business_id = ? FOR UPDATE", id, bid).Scan(&cur).Error; err != nil {
		fail(c, err)
		return
	}
	if !cur.Found {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This bill was not found.", nil))
		return
	}
	left := cur.Amount - cur.AmountPaid
	if left == 0 {
		response.Err(c, usererr.WithMessage(usererr.CodeAlreadyProcessed, "This bill is already fully paid.", nil))
		return
	}
	if in.Amount <= 0 || in.Amount > left {
		response.Err(c, usererr.Field("amount", fmt.Sprintf("Enter an amount up to the ₦%s outstanding.", nairaPlain(left)), nil))
		return
	}
	ref := strings.TrimSpace(in.Reference)
	if err := db.Exec(`INSERT INTO fee_payments (business_id, bill_id, amount, method, reference, paid_on, note, recorded_by)
		VALUES (?, ?, ?, ?, nullif(?, ''), ?::date, nullif(?, ''), ?)`,
		bid, id, in.Amount, in.Method, ref, paidOn.Format("2006-01-02"), strings.TrimSpace(in.Note), uid).Error; err != nil {
		fail(c, err)
		return
	}
	b, pays, err := h.bill(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	msg := "Payment recorded. The bill is fully paid."
	if b.Outstanding > 0 {
		msg = fmt.Sprintf("Payment recorded. ₦%s is still outstanding.", nairaPlain(b.Outstanding))
	}
	response.Success(c, 201, msg, gin.H{"bill": b, "payments": pays})
}

// POST /fees/payments/:id/reverse (owner) — undo a payment recorded by
// mistake. The original stays in the history alongside the reversal.
func (h *Handler) ReversePayment(c *gin.Context) {
	bid, uid := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	var in paymentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if len(strings.TrimSpace(in.Reason)) < 3 {
		response.Err(c, usererr.Field("reason", "Say why this payment is being reversed.", nil))
		return
	}
	db := h.tx(c)
	var p struct {
		BillID   uuid.UUID
		Amount   int64
		Method   string
		Reversed bool
	}
	if err := db.Raw(`SELECT p.bill_id, p.amount, p.method, EXISTS (SELECT 1 FROM fee_payments r WHERE r.reverses_id = p.id) AS reversed
		FROM fee_payments p WHERE p.id = ? AND p.business_id = ?`, id, bid).Scan(&p).Error; err != nil {
		fail(c, err)
		return
	}
	if p.BillID == uuid.Nil {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This payment was not found.", nil))
		return
	}
	if p.Amount < 0 {
		response.Err(c, usererr.WithMessage(usererr.CodeConflict, "A reversal cannot itself be reversed. Record the payment again instead.", nil))
		return
	}
	if p.Reversed {
		response.Err(c, usererr.WithMessage(usererr.CodeAlreadyProcessed, "This payment has already been reversed.", nil))
		return
	}
	if err := db.Exec("SELECT 1 FROM fee_bills WHERE id = ? FOR UPDATE", p.BillID).Error; err != nil {
		fail(c, err)
		return
	}
	if err := db.Exec(`INSERT INTO fee_payments (business_id, bill_id, amount, method, paid_on, note, reverses_id, recorded_by)
		VALUES (?, ?, ?, ?, ?::date, ?, ?, ?)`, bid, p.BillID, -p.Amount, p.Method, today().Format("2006-01-02"),
		"Reversed: "+strings.TrimSpace(in.Reason), id, uid).Error; err != nil {
		fail(c, err)
		return
	}
	b, pays, err := h.bill(db, bid, p.BillID)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 201, "Payment reversed. The amount is owed again.", gin.H{"bill": b, "payments": pays})
}

// GET /fees/summary?period=YYYY-MM — totals for a month (default: this month).
func (h *Handler) Summary(c *gin.Context) {
	bid, _ := ids(c)
	m := feerules.MonthStart(today())
	if p := c.Query("period"); p != "" {
		var err error
		if m, err = parseMonth(p); err != nil {
			response.Err(c, usererr.Field("period", "Choose a month.", err))
			return
		}
	}
	var s struct {
		Bills       int   `json:"bills"`
		Billed      int64 `json:"billed"`
		Collected   int64 `json:"collected"`
		Outstanding int64 `json:"outstanding"`
		Paid        int   `json:"paid"`
		PartPaid    int   `json:"part_paid"`
		Overdue     int   `json:"overdue"`
		OverdueAmt  int64 `json:"overdue_amount"`
	}
	t := today().Format("2006-01-02")
	if err := h.tx(c).Raw(`
		SELECT count(*) AS bills, coalesce(sum(amount), 0) AS billed, coalesce(sum(amount_paid), 0) AS collected,
		       coalesce(sum(amount - amount_paid), 0) AS outstanding,
		       count(*) FILTER (WHERE status = 'paid') AS paid,
		       count(*) FILTER (WHERE status = 'part_paid') AS part_paid,
		       count(*) FILTER (WHERE status <> 'paid' AND due_date < ?::date) AS overdue,
		       coalesce(sum(amount - amount_paid) FILTER (WHERE status <> 'paid' AND due_date < ?::date), 0) AS overdue_amt
		  FROM fee_bills WHERE business_id = ? AND period = ?::date`, t, t, bid, m.Format("2006-01-02")).Scan(&s).Error; err != nil {
		fail(c, err)
		return
	}
	var all struct{ Outstanding, Overdue int64 }
	if err := h.tx(c).Raw(`SELECT coalesce(sum(amount - amount_paid), 0) AS outstanding,
		coalesce(sum(amount - amount_paid) FILTER (WHERE due_date < ?::date), 0) AS overdue
		FROM fee_bills WHERE business_id = ? AND status <> 'paid'`, t, bid).Scan(&all).Error; err != nil {
		fail(c, err)
		return
	}
	response.OK(c, gin.H{"period": m.Format("2006-01"), "month": s,
		"all_time_outstanding": all.Outstanding, "all_time_overdue": all.Overdue})
}

func nairaPlain(kobo int64) string {
	s := fmt.Sprint(kobo / 100)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if k := kobo % 100; k != 0 {
		return fmt.Sprintf("%s.%02d", b.String(), k)
	}
	return b.String()
}
