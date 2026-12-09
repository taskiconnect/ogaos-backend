// Package tickets runs event ticket sales: public event pages, orders that
// hold tickets while the buyer pays, Paystack split payments (OgaOS keeps a
// flat service charge; the rest is settled by Paystack straight to the
// business's bank account), issuing tickets the moment payment is confirmed,
// and checking tickets in at the door.
package tickets

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/entitlement"
	"ogaos-backend/internal/external/paystack"
	"ogaos-backend/internal/pkg/usererr"
	rules "ogaos-backend/internal/ticketrules"
)

// Payments is the part of the Paystack client ticketing uses.
type Payments interface {
	CreateSubaccount(paystack.CreateSubaccountRequest) (*paystack.CreateSubaccountResponse, error)
	InitializeTransaction(paystack.InitializeTransactionRequest) (*paystack.InitializeTransactionResponse, error)
	VerifyTransaction(reference string) (*paystack.VerifyTransactionResponse, error)
}

type Service struct {
	db          *gorm.DB
	pay         Payments
	frontendURL string
}

func NewService(db *gorm.DB, pay Payments, frontendURL string) *Service {
	return &Service{db: db, pay: pay, frontendURL: strings.TrimRight(frontendURL, "/")}
}

func msg(code usererr.Code, text string) error { return usererr.WithMessage(code, text, nil) }

// ── Paystack subaccounts ──────────────────────────────────────────────────

// EnsureSubaccount returns the Paystack subaccount of the business's verified
// default bank account, creating it the first time.
func (s *Service) EnsureSubaccount(db *gorm.DB, businessID uuid.UUID) (string, error) {
	var acct struct {
		ID                     uuid.UUID
		BankCode               string
		AccountNumber          string
		PaystackSubaccountCode *string
		BusinessName           string
		OwnerEmail             string
	}
	err := db.Raw(`
		SELECT a.id, a.bank_code, a.account_number, a.paystack_subaccount_code, b.name AS business_name,
		       coalesce((SELECT u.email FROM business_users bu JOIN users u ON u.id = bu.user_id
		                  WHERE bu.business_id = b.id AND bu.role = 'owner' ORDER BY bu.created_at LIMIT 1), '') AS owner_email
		  FROM business_payout_accounts a JOIN businesses b ON b.id = a.business_id
		 WHERE a.business_id = ? AND a.is_default AND a.is_verified
		 ORDER BY a.created_at DESC LIMIT 1`, businessID).Scan(&acct).Error
	if err != nil {
		return "", usererr.New(usererr.CodeServiceUnavailable, err)
	}
	if acct.ID == uuid.Nil {
		return "", msg(usererr.CodeBankAccountError,
			"Add and verify your bank account in Settings → Payout account before selling paid tickets. Ticket money is paid straight into it.")
	}
	if acct.PaystackSubaccountCode != nil && *acct.PaystackSubaccountCode != "" {
		return *acct.PaystackSubaccountCode, nil
	}
	if s.pay == nil {
		return "", msg(usererr.CodeProviderUnavailable, "Payments are not set up on this server yet.")
	}
	res, err := s.pay.CreateSubaccount(paystack.CreateSubaccountRequest{
		BusinessName:        acct.BusinessName,
		SettlementBank:      acct.BankCode,
		AccountNumber:       acct.AccountNumber,
		PercentageCharge:    0, // OgaOS takes only the flat service charge, set per payment
		Description:         "OgaOS event tickets",
		PrimaryContactEmail: acct.OwnerEmail,
	})
	if err != nil {
		return "", usererr.New(usererr.CodeProviderUnavailable, err)
	}
	if !res.Status || res.Data.SubaccountCode == "" {
		return "", usererr.WithMessage(usererr.CodeBankAccountError,
			"Paystack could not register your bank account for ticket payments. Check the account in Settings → Payout account and try again.",
			fmt.Errorf("paystack: %s", res.Message))
	}
	if err := db.Exec("UPDATE business_payout_accounts SET paystack_subaccount_code = ?, updated_at = now() WHERE id = ?",
		res.Data.SubaccountCode, acct.ID).Error; err != nil {
		return "", usererr.New(usererr.CodeServiceUnavailable, err)
	}
	return res.Data.SubaccountCode, nil
}

// ── Public event page ─────────────────────────────────────────────────────

type PublicTicketType struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	Price       int64     `json:"price"`
	Available   int       `json:"available"`
}

// FeeRules lets the event page show exactly what the buyer will pay.
type FeeRules struct {
	ServiceCharge int64 `json:"service_charge"`
	PercentBps    int64 `json:"paystack_percent_bps"`
	Flat          int64 `json:"paystack_flat"`
	FlatFrom      int64 `json:"paystack_flat_from"`
	Cap           int64 `json:"paystack_cap"`
}

var feeRules = FeeRules{rules.ServiceChargeKobo, rules.PaystackPercentBps, rules.PaystackFlatKobo, rules.PaystackFlatFromKobo, rules.PaystackCapKobo}

type PublicEvent struct {
	ID            uuid.UUID          `json:"id"`
	Slug          string             `json:"slug"`
	Title         string             `json:"title"`
	Description   *string            `json:"description"`
	Venue         string             `json:"venue"`
	StartsAt      time.Time          `json:"starts_at"`
	EndsAt        *time.Time         `json:"ends_at"`
	CoverImageURL *string            `json:"cover_image_url"`
	MaxPerOrder   int                `json:"max_per_order"`
	BusinessName  string             `json:"business_name"`
	BusinessSlug  string             `json:"business_slug"`
	BusinessLogo  *string            `json:"business_logo"`
	SalesOpen     bool               `json:"sales_open"`
	ClosedReason  string             `json:"closed_reason,omitempty"`
	ServiceCharge int64              `json:"service_charge"`
	FeeMode       string             `json:"fee_mode"` // absorb | pass_on
	Fees          FeeRules           `json:"fees"`     // so the page can show the buyer's total as they choose
	TicketTypes   []PublicTicketType `json:"ticket_types"`
	businessID    uuid.UUID
	status        string
	salesEnd      *time.Time
}

func (s *Service) loadPublic(ctx context.Context, db *gorm.DB, slug string) (*PublicEvent, error) {
	var row struct {
		ID            uuid.UUID
		BusinessID    uuid.UUID
		Slug          string
		Title         string
		Description   *string
		Venue         string
		StartsAt      time.Time
		EndsAt        *time.Time
		SalesEndAt    *time.Time
		CoverImageURL *string
		Status        string
		MaxPerOrder   int
		FeeMode       string
		BusinessName  string
		BusinessSlug  string
		BusinessLogo  *string
	}
	if err := db.Raw(`
		SELECT e.id, e.business_id, e.slug, e.title, e.description, e.venue, e.starts_at, e.ends_at, e.sales_end_at,
		       e.cover_image_url, e.status, e.max_per_order, e.fee_mode, b.name AS business_name, b.slug AS business_slug, b.logo_url AS business_logo
		  FROM events e JOIN businesses b ON b.id = e.business_id
		 WHERE e.slug = ? AND e.status <> 'draft'`, strings.ToLower(strings.TrimSpace(slug))).Scan(&row).Error; err != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, err)
	}
	if row.ID == uuid.Nil {
		return nil, msg(usererr.CodeNotFound, "This event was not found. Check the link you were sent.")
	}
	ev := &PublicEvent{
		ID: row.ID, Slug: row.Slug, Title: row.Title, Description: row.Description, Venue: row.Venue,
		StartsAt: row.StartsAt, EndsAt: row.EndsAt, CoverImageURL: row.CoverImageURL, MaxPerOrder: row.MaxPerOrder,
		BusinessName: row.BusinessName, BusinessSlug: row.BusinessSlug, BusinessLogo: row.BusinessLogo,
		ServiceCharge: rules.ServiceChargeKobo, FeeMode: row.FeeMode, Fees: feeRules, businessID: row.BusinessID, status: row.Status, salesEnd: row.SalesEndAt,
	}
	ev.SalesOpen, ev.ClosedReason = rules.SalesOpen(time.Now(), row.Status, row.StartsAt, row.SalesEndAt)
	if ev.SalesOpen {
		// A business that no longer has ticketing in its package stops selling.
		if ent, err := entitlement.For(ctx, db, row.BusinessID); err != nil || !ent.Has(entitlement.EventTickets) {
			ev.SalesOpen, ev.ClosedReason = false, "Ticket sales for this event are paused."
		}
	}
	if err := db.Raw(`SELECT id, name, description, price, quantity - reserved AS available
		FROM event_ticket_types WHERE event_id = ? AND is_active ORDER BY sort_order, price`, row.ID).Scan(&ev.TicketTypes).Error; err != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, err)
	}
	if ev.TicketTypes == nil {
		ev.TicketTypes = []PublicTicketType{}
	}
	return ev, nil
}

func (s *Service) PublicEvent(ctx context.Context, slug string) (*PublicEvent, error) {
	return s.loadPublic(ctx, s.db.WithContext(ctx), slug)
}

// ── Buying tickets ────────────────────────────────────────────────────────

type OrderInput struct {
	BuyerName  string `json:"buyer_name"`
	BuyerEmail string `json:"buyer_email"`
	BuyerPhone string `json:"buyer_phone"`
	Items      []struct {
		TicketTypeID uuid.UUID `json:"ticket_type_id"`
		Quantity     int       `json:"quantity"`
	} `json:"items"`
}

type OrderResult struct {
	Reference        string `json:"reference"`
	AuthorizationURL string `json:"authorization_url,omitempty"` // paid: go to Paystack
	AccessToken      string `json:"access_token,omitempty"`      // free: tickets are ready
	Subtotal         int64  `json:"subtotal"`
	BuyerFees        int64  `json:"buyer_fees"`
	Total            int64  `json:"total"`
}

func validEmail(e string) bool {
	at := strings.LastIndex(e, "@")
	return at > 0 && at < len(e)-3 && strings.Contains(e[at:], ".") && !strings.ContainsAny(e, " ,;")
}

// CreateOrder holds the chosen tickets for 30 minutes and starts payment.
// Free orders are confirmed at once.
func (s *Service) CreateOrder(ctx context.Context, slug string, in OrderInput) (*OrderResult, error) {
	db := s.db.WithContext(ctx)
	ev, err := s.loadPublic(ctx, db, slug)
	if err != nil {
		return nil, err
	}
	if !ev.SalesOpen {
		return nil, msg(usererr.CodeConflict, ev.ClosedReason)
	}
	in.BuyerName = strings.Join(strings.Fields(in.BuyerName), " ")
	in.BuyerEmail = strings.ToLower(strings.TrimSpace(in.BuyerEmail))
	in.BuyerPhone = strings.TrimSpace(in.BuyerPhone)
	if len(in.BuyerName) < 3 || len(in.BuyerName) > 160 || !strings.Contains(in.BuyerName, " ") {
		return nil, usererr.Field("buyer_name", "Enter your full name (first and last name). It is printed on your ticket.", nil)
	}
	if len(in.BuyerPhone) > 30 {
		return nil, usererr.Field("buyer_phone", "Enter a valid phone number.", nil)
	}
	byID := map[uuid.UUID]PublicTicketType{}
	for _, t := range ev.TicketTypes {
		byID[t.ID] = t
	}
	qty := map[uuid.UUID]int{}
	var quantities []int
	var lines []rules.Line
	for _, it := range in.Items {
		t, ok := byID[it.TicketTypeID]
		if !ok {
			return nil, usererr.Field("items", "One of the tickets you chose is no longer on sale. Refresh the page.", nil)
		}
		if it.Quantity == 0 {
			continue
		}
		if qty[it.TicketTypeID] > 0 {
			return nil, usererr.Field("items", "Each ticket type can appear once in an order.", nil)
		}
		qty[it.TicketTypeID] = it.Quantity
		quantities = append(quantities, it.Quantity)
		lines = append(lines, rules.Line{UnitPrice: t.Price, Quantity: it.Quantity})
	}
	if err := rules.CheckQuantities(quantities, ev.MaxPerOrder); err != nil {
		return nil, usererr.Field("items", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".", err)
	}
	totals := rules.Price(lines, ev.FeeMode)
	if totals.Total > 0 && !validEmail(in.BuyerEmail) {
		return nil, usererr.Field("buyer_email", "Enter your email address. The payment page needs it for your receipt.", nil)
	}
	if in.BuyerEmail != "" && !validEmail(in.BuyerEmail) {
		return nil, usererr.Field("buyer_email", "Enter a valid email address, or leave it empty.", nil)
	}
	subaccount := ""
	if totals.Total > 0 {
		// The business's current bank account; registered with Paystack the
		// first time it is needed (e.g. after the owner changed accounts).
		code, err := s.EnsureSubaccount(db, ev.businessID)
		if err != nil {
			log.Printf("[TICKETS] event %s cannot take payments: %v", ev.Slug, err)
			return nil, msg(usererr.CodeConflict, "This event cannot take payments right now. Please contact the organiser.")
		}
		subaccount = code
	}

	reference, err := rules.NewReference()
	if err != nil {
		return nil, usererr.New(usererr.CodeInternal, err)
	}
	token, err := rules.NewAccessToken()
	if err != nil {
		return nil, usererr.New(usererr.CodeInternal, err)
	}
	// gorm cannot scan a single UUID column into a bare uuid.UUID (it is an
	// array type), so the new ID is read through a struct.
	var ret struct{ ID uuid.UUID }
	var orderID uuid.UUID
	// Hold the tickets. The UPDATE only succeeds while enough are left, so two
	// buyers can never take the last ticket together.
	err = db.Transaction(func(tx *gorm.DB) error {
		for id, q := range qty {
			res := tx.Exec(`UPDATE event_ticket_types SET reserved = reserved + ?, updated_at = now()
				WHERE id = ? AND event_id = ? AND is_active AND reserved + ? <= quantity`, q, id, ev.ID, q)
			if res.Error != nil {
				return usererr.New(usererr.CodeServiceUnavailable, res.Error)
			}
			if res.RowsAffected == 0 {
				left := byID[id].Available
				if left <= 0 {
					return msg(usererr.CodeOutOfStock, fmt.Sprintf("%s tickets are sold out.", byID[id].Name))
				}
				return msg(usererr.CodeInsufficientStock, fmt.Sprintf("Only %d %s tickets are left.", left, byID[id].Name))
			}
		}
		status, paidAt := "pending", (*time.Time)(nil)
		if totals.Total == 0 {
			now := time.Now()
			status, paidAt = "paid", &now
		}
		var sub *string
		if subaccount != "" {
			sub = &subaccount
		}
		var email, phone *string
		if in.BuyerEmail != "" {
			email = &in.BuyerEmail
		}
		if in.BuyerPhone != "" {
			phone = &in.BuyerPhone
		}
		if err := tx.Raw(`INSERT INTO ticket_orders (business_id, event_id, reference, access_token, buyer_name, buyer_email,
				buyer_phone, fee_mode, subtotal, buyer_fees, total, service_charge, processing_fee, business_gets,
				subaccount_code, status, expires_at, paid_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			ev.businessID, ev.ID, reference, token, in.BuyerName, email, phone, ev.FeeMode, totals.Subtotal, totals.BuyerFees,
			totals.Total, totals.ServiceCharge, totals.ProcessingFee, totals.BusinessGets,
			sub, status, time.Now().Add(rules.HoldFor), paidAt).Scan(&ret).Error; err != nil {
			return usererr.New(usererr.CodeServiceUnavailable, err)
		}
		orderID = ret.ID
		for id, q := range qty {
			if err := tx.Exec(`INSERT INTO ticket_order_items (order_id, ticket_type_id, type_name, unit_price, quantity)
				VALUES (?, ?, ?, ?, ?)`, orderID, id, byID[id].Name, byID[id].Price, q).Error; err != nil {
				return usererr.New(usererr.CodeServiceUnavailable, err)
			}
		}
		if totals.Total == 0 {
			return issueTickets(tx, orderID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &OrderResult{Reference: reference, Subtotal: totals.Subtotal, BuyerFees: totals.BuyerFees, Total: totals.Total}
	if totals.Total == 0 {
		out.AccessToken = token
		return out, nil
	}
	// Start the payment outside the transaction so slow responses from
	// Paystack never hold other buyers up.
	init, err := s.startPayment(ev, reference, orderID, in.BuyerEmail, totals, subaccount)
	if err != nil {
		s.release(context.Background(), orderID, "cancelled")
		return nil, err
	}
	out.AuthorizationURL = init
	return out, nil
}

func (s *Service) startPayment(ev *PublicEvent, reference string, orderID uuid.UUID, email string, t rules.Totals, subaccount string) (string, error) {
	if s.pay == nil {
		return "", msg(usererr.CodeProviderUnavailable, "Payments are not available right now. Please try again shortly.")
	}
	res, err := s.pay.InitializeTransaction(paystack.InitializeTransactionRequest{
		Email:     email,
		Amount:    t.Total,
		Reference: reference,
		// Paystack adds ?trxref=…&reference=… itself, so the address carries no query.
		Callback:  fmt.Sprintf("%s/events/%s/tickets", s.frontendURL, ev.Slug),
		Metadata: map[string]interface{}{
			"type": "event_ticket", "order_id": orderID.String(), "event_id": ev.ID.String(),
			"business_id": ev.businessID.String(),
		},
		Subaccount:        subaccount,
		TransactionCharge: t.ServiceCharge, // OgaOS's ₦100; everything else goes to the business
		// Paystack's fee comes out of the business's share. When the event
		// passes fees on, the buyer's total was grossed up to cover it.
		Bearer: "subaccount",
	})
	if err != nil {
		return "", usererr.New(usererr.CodeProviderUnavailable, err)
	}
	if !res.Status || res.Data.AuthorizationURL == "" {
		return "", usererr.WithMessage(usererr.CodeProviderUnavailable,
			"We could not open the payment page. Please try again.", fmt.Errorf("paystack: %s", res.Message))
	}
	return res.Data.AuthorizationURL, nil
}

// issueTickets creates one ticket per seat in a paid order, each with its
// own code. Safe to call twice: a second call finds the tickets exist.
func issueTickets(tx *gorm.DB, orderID uuid.UUID) error {
	var existing int64
	if err := tx.Raw("SELECT count(*) FROM tickets WHERE order_id = ?", orderID).Scan(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	var items []struct {
		TicketTypeID uuid.UUID
		Quantity     int
		EventID      uuid.UUID
		BusinessID   uuid.UUID
		BuyerName    string
	}
	if err := tx.Raw(`SELECT i.ticket_type_id, i.quantity, o.event_id, o.business_id, o.buyer_name
		FROM ticket_order_items i JOIN ticket_orders o ON o.id = i.order_id
		LEFT JOIN event_ticket_types t ON t.id = i.ticket_type_id
		WHERE i.order_id = ? ORDER BY t.sort_order, i.unit_price DESC`, orderID).Scan(&items).Error; err != nil {
		return err
	}
	seq := 0
	for _, it := range items {
		for i := 0; i < it.Quantity; i++ {
			seq++
			for attempt := 0; ; attempt++ {
				code, err := rules.NewTicketCode()
				if err != nil {
					return err
				}
				res := tx.Exec(`INSERT INTO tickets (order_id, event_id, business_id, ticket_type_id, code, holder_name, seq)
					VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (code) DO NOTHING`,
					orderID, it.EventID, it.BusinessID, it.TicketTypeID, code, it.BuyerName, seq)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 1 {
					break
				}
				if attempt > 5 {
					return errors.New("could not create a unique ticket code")
				}
			}
		}
	}
	return nil
}

// MarkPaid confirms a Paystack payment and issues the tickets. Called by the
// webhook and when the buyer returns from Paystack; safe to run twice.
func (s *Service) MarkPaid(ctx context.Context, reference string, amount int64, currency, channel string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var o struct {
			ID       uuid.UUID
			Status   string
			Total    int64
			Released bool
		}
		if err := tx.Raw("SELECT id, status, total, released FROM ticket_orders WHERE reference = ? FOR UPDATE", reference).Scan(&o).Error; err != nil {
			return err
		}
		if o.ID == uuid.Nil {
			return fmt.Errorf("ticket order %s not found", reference)
		}
		if o.Status == "paid" {
			return issueTickets(tx, o.ID)
		}
		if amount != o.Total || currency != "NGN" {
			return fmt.Errorf("ticket payment mismatch ref=%s paid=%d %s expected=%d NGN", reference, amount, currency, o.Total)
		}
		if o.Released {
			// Paid after the hold ran out: take the tickets again if they
			// are still there. The buyer has paid, so the tickets are issued
			// either way; the owner sees the order as paid.
			var items []struct {
				TicketTypeID uuid.UUID
				Quantity     int
			}
			if err := tx.Raw("SELECT ticket_type_id, quantity FROM ticket_order_items WHERE order_id = ?", o.ID).Scan(&items).Error; err != nil {
				return err
			}
			for _, it := range items {
				res := tx.Exec(`UPDATE event_ticket_types SET reserved = reserved + ? WHERE id = ? AND reserved + ? <= quantity`,
					it.Quantity, it.TicketTypeID, it.Quantity)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					log.Printf("[TICKETS] order %s paid after its hold expired and its tickets were resold; issuing anyway", reference)
				}
			}
		}
		if err := tx.Exec(`UPDATE ticket_orders SET status = 'paid', released = false, paid_at = now(),
			paystack_channel = nullif(?, ''), updated_at = now() WHERE id = ?`, channel, o.ID).Error; err != nil {
			return err
		}
		return issueTickets(tx, o.ID)
	})
}

// Confirm is called when the buyer comes back from Paystack. It checks the
// payment with Paystack (so tickets do not wait for the webhook) and returns
// the access token once paid.
func (s *Service) Confirm(ctx context.Context, reference string) (status, token string, err error) {
	var o struct {
		Status      string
		AccessToken string
	}
	if err := s.db.WithContext(ctx).Raw("SELECT status, access_token FROM ticket_orders WHERE reference = ?", reference).Scan(&o).Error; err != nil {
		return "", "", usererr.New(usererr.CodeServiceUnavailable, err)
	}
	if o.Status == "" {
		return "", "", msg(usererr.CodeNotFound, "We could not find this order. Check the link from your payment.")
	}
	if o.Status == "paid" {
		return "paid", o.AccessToken, nil
	}
	if s.pay == nil {
		return o.Status, "", nil
	}
	v, err := s.pay.VerifyTransaction(reference)
	if err != nil {
		return o.Status, "", nil // try again shortly; the webhook may also arrive
	}
	if v.Status && v.Data.Status == "success" {
		if err := s.MarkPaid(ctx, reference, v.Data.Amount, v.Data.Currency, v.Data.Channel); err != nil {
			return "", "", usererr.WithMessage(usererr.CodePaymentReceived,
				"We received your payment and are preparing your tickets. Please refresh in a minute.", err)
		}
		return "paid", o.AccessToken, nil
	}
	if v.Data.Status == "failed" || v.Data.Status == "abandoned" {
		return "failed", "", nil
	}
	return o.Status, "", nil
}

// release gives held tickets back when an order is not paid.
func (s *Service) release(ctx context.Context, orderID uuid.UUID, status string) {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE ticket_orders SET status = ?, released = true, updated_at = now()
			WHERE id = ? AND status = 'pending' AND NOT released`, status, orderID)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		return tx.Exec(`UPDATE event_ticket_types t SET reserved = t.reserved - i.quantity, updated_at = now()
			FROM ticket_order_items i WHERE i.order_id = ? AND t.id = i.ticket_type_id`, orderID).Error
	})
	if err != nil {
		log.Printf("[TICKETS] releasing order %s failed: %v", orderID, err)
	}
}

// ExpireHolds gives back tickets from orders not paid within the hold time.
func (s *Service) ExpireHolds(ctx context.Context) {
	var ids []uuid.UUID
	if err := s.db.WithContext(ctx).Raw(`SELECT id FROM ticket_orders WHERE status = 'pending' AND expires_at < now() LIMIT 500`).Scan(&ids).Error; err != nil {
		log.Printf("[TICKETS] finding expired holds failed: %v", err)
		return
	}
	for _, id := range ids {
		s.release(ctx, id, "expired")
	}
}

// ── The buyer's tickets ───────────────────────────────────────────────────

type IssuedTicket struct {
	Code       string     `json:"code"`
	TypeName   string     `json:"type_name"`
	HolderName string     `json:"holder_name"`
	Seq        int        `json:"seq"`
	Status     string     `json:"status"`
	UsedAt     *time.Time `json:"checked_in_at"`
}

type BuyerTickets struct {
	Reference string         `json:"reference"`
	Status    string         `json:"status"`
	BuyerName string         `json:"buyer_name"`
	Subtotal  int64          `json:"subtotal"`
	BuyerFees int64          `json:"buyer_fees"`
	Total     int64          `json:"total"`
	PaidAt    *time.Time     `json:"paid_at"`
	Event     PublicEvent    `json:"event"`
	Tickets   []IssuedTicket `json:"tickets"`
	Count     int            `json:"count"`
}

func (s *Service) TicketsByToken(ctx context.Context, token string) (*BuyerTickets, error) {
	db := s.db.WithContext(ctx)
	var o struct {
		ID        uuid.UUID
		Reference string
		Status    string
		BuyerName string
		Subtotal  int64
		BuyerFees int64
		Total     int64
		PaidAt    *time.Time
		Slug      string
	}
	if len(token) < 40 {
		return nil, msg(usererr.CodeNotFound, "These tickets were not found. Use the link from your purchase.")
	}
	if err := db.Raw(`SELECT o.id, o.reference, o.status, o.buyer_name, o.subtotal, o.buyer_fees, o.total, o.paid_at, e.slug
		FROM ticket_orders o JOIN events e ON e.id = o.event_id WHERE o.access_token = ?`, token).Scan(&o).Error; err != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, err)
	}
	if o.ID == uuid.Nil {
		return nil, msg(usererr.CodeNotFound, "These tickets were not found. Use the link from your purchase.")
	}
	ev, err := s.loadPublic(ctx, db, o.Slug)
	if err != nil {
		return nil, err
	}
	out := &BuyerTickets{Reference: o.Reference, Status: o.Status, BuyerName: o.BuyerName, Subtotal: o.Subtotal,
		BuyerFees: o.BuyerFees, Total: o.Total, PaidAt: o.PaidAt, Event: *ev, Tickets: []IssuedTicket{}}
	out.Event.TicketTypes = nil
	if o.Status == "paid" {
		if err := db.Raw(`SELECT t.code, ty.name AS type_name, t.holder_name, t.seq, t.status, t.checked_in_at AS used_at
			FROM tickets t JOIN event_ticket_types ty ON ty.id = t.ticket_type_id WHERE t.order_id = ? ORDER BY t.seq`, o.ID).Scan(&out.Tickets).Error; err != nil {
			return nil, usererr.New(usererr.CodeServiceUnavailable, err)
		}
	}
	out.Count = len(out.Tickets)
	return out, nil
}

// ── At the door ───────────────────────────────────────────────────────────

type CheckInResult struct {
	Result     string     `json:"result"` // admitted | already_used | cancelled | not_found | other_event
	Message    string     `json:"message"`
	Code       string     `json:"code"`
	HolderName string     `json:"holder_name,omitempty"`
	TypeName   string     `json:"type_name,omitempty"`
	Seq        int        `json:"seq,omitempty"`
	Of         int        `json:"of,omitempty"`
	UsedAt     *time.Time `json:"checked_in_at,omitempty"`
}

// CheckIn admits a ticket once. A second scan of the same ticket says when it
// was first used.
func (s *Service) CheckIn(db *gorm.DB, businessID, eventID, userID uuid.UUID, raw string) (*CheckInResult, error) {
	code := rules.NormaliseCode(raw)
	r := &CheckInResult{Code: code}
	if code == "" {
		return nil, usererr.Field("code", "Scan the QR code or type the ticket code.", nil)
	}
	var t struct {
		ID         uuid.UUID
		EventID    uuid.UUID
		Status     string
		HolderName string
		TypeName   string
		Seq        int
		Of         int
		UsedAt     *time.Time
	}
	load := func() error {
		return db.Raw(`SELECT t.id, t.event_id, t.status, t.holder_name, ty.name AS type_name, t.seq,
			(SELECT count(*) FROM tickets x WHERE x.order_id = t.order_id) AS of, t.checked_in_at AS used_at
			FROM tickets t JOIN event_ticket_types ty ON ty.id = t.ticket_type_id
			WHERE t.code = ? AND t.business_id = ?`, code, businessID).Scan(&t).Error
	}
	if err := load(); err != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, err)
	}
	fill := func() {
		r.HolderName, r.TypeName, r.Seq, r.Of, r.UsedAt = t.HolderName, t.TypeName, t.Seq, t.Of, t.UsedAt
	}
	switch {
	case t.ID == uuid.Nil:
		r.Result, r.Message = "not_found", "No ticket has this code. Do not admit."
		return r, nil
	case t.EventID != eventID:
		r.Result, r.Message = "other_event", "This ticket is for a different event. Do not admit."
		fill()
		return r, nil
	case t.Status == "cancelled":
		r.Result, r.Message = "cancelled", "This ticket was cancelled. Do not admit."
		fill()
		return r, nil
	}
	res := db.Exec(`UPDATE tickets SET status = 'used', checked_in_at = now(), checked_in_by = ?
		WHERE id = ? AND status = 'valid'`, userID, t.ID)
	if res.Error != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, res.Error)
	}
	if err := load(); err != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, err)
	}
	fill()
	if res.RowsAffected == 1 {
		r.Result, r.Message = "admitted", "Valid ticket. Admit."
		return r, nil
	}
	r.Result = "already_used"
	r.Message = "This ticket has already been used. Do not admit."
	if t.UsedAt != nil {
		r.Message = fmt.Sprintf("Already used at %s. Do not admit.", t.UsedAt.In(time.FixedZone("WAT", 3600)).Format("3:04 PM, 2 Jan"))
	}
	return r, nil
}
