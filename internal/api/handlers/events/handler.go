// Package events serves event ticketing: the owner's events and ticket
// types, sales, check-in at the door, and the public pages buyers use.
package events

import (
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/api/response"
	"ogaos-backend/internal/pkg/requestdb"
	"ogaos-backend/internal/pkg/usererr"
	rules "ogaos-backend/internal/ticketrules"
	"ogaos-backend/internal/tickets"
)

type Handler struct {
	db  *gorm.DB
	svc *tickets.Service
}

func NewHandler(db *gorm.DB, svc *tickets.Service) *Handler { return &Handler{db: db, svc: svc} }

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
func notFound(c *gin.Context) {
	response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This event was not found.", nil))
}

// ── Owner: events ─────────────────────────────────────────────────────────

type TicketType struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description"`
	Price       int64     `json:"price"`
	Quantity    int       `json:"quantity"`
	Sold        int       `json:"sold"`
	Held        int       `json:"held"` // waiting for payment
	Available   int       `json:"available"`
	SortOrder   int       `json:"sort_order"`
	IsActive    bool      `json:"is_active"`
	Reserved    int       `json:"-"`
}

type Event struct {
	ID          uuid.UUID    `json:"id"`
	Slug        string       `json:"slug"`
	Title       string       `json:"title"`
	Description *string      `json:"description"`
	Venue       string       `json:"venue"`
	StartsAt    time.Time    `json:"starts_at"`
	EndsAt      *time.Time   `json:"ends_at"`
	SalesEndAt  *time.Time   `json:"sales_end_at"`
	Status      string       `json:"status"`
	MaxPerOrder int          `json:"max_per_order"`
	FeeMode     string       `json:"fee_mode"` // absorb | pass_on
	TicketsSold int          `json:"tickets_sold"`
	CheckedIn   int          `json:"checked_in"`
	Revenue     int64        `json:"revenue"` // what Paystack settles to the business (kobo), after fees
	Orders      int          `json:"orders"`
	CreatedAt   time.Time    `json:"created_at"`
	TicketTypes []TicketType `json:"ticket_types,omitempty" gorm:"-"` // loaded separately
}

const eventSelect = `e.id, e.slug, e.title, e.description, e.venue, e.starts_at, e.ends_at, e.sales_end_at, e.status,
	e.max_per_order, e.created_at,
	(SELECT count(*) FROM tickets t WHERE t.event_id = e.id AND t.status <> 'cancelled') AS tickets_sold,
	(SELECT count(*) FROM tickets t WHERE t.event_id = e.id AND t.status = 'used') AS checked_in,
	e.fee_mode,
	(SELECT coalesce(sum(o.business_gets), 0) FROM ticket_orders o WHERE o.event_id = e.id AND o.status = 'paid') AS revenue,
	(SELECT count(*) FROM ticket_orders o WHERE o.event_id = e.id AND o.status = 'paid') AS orders`

func (h *Handler) load(db *gorm.DB, bid, id uuid.UUID) (*Event, error) {
	var rows []Event
	if err := db.Table("events e").Select(eventSelect).Where("e.business_id = ? AND e.id = ?", bid, id).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	ev := &rows[0]
	if err := db.Raw(`SELECT ty.id, ty.name, ty.description, ty.price, ty.quantity, ty.sort_order, ty.is_active,
			(SELECT count(*) FROM tickets t WHERE t.ticket_type_id = ty.id AND t.status <> 'cancelled') AS sold,
			ty.reserved, ty.quantity - ty.reserved AS available
		FROM event_ticket_types ty WHERE ty.event_id = ? ORDER BY ty.sort_order, ty.price`, id).Scan(&ev.TicketTypes).Error; err != nil {
		return nil, err
	}
	for i := range ev.TicketTypes {
		ev.TicketTypes[i].Held = max(0, ev.TicketTypes[i].Reserved-ev.TicketTypes[i].Sold)
	}
	if ev.TicketTypes == nil {
		ev.TicketTypes = []TicketType{}
	}
	return ev, nil
}

// GET /events
func (h *Handler) List(c *gin.Context) {
	bid, _ := ids(c)
	var rows []Event
	if err := h.tx(c).Table("events e").Select(eventSelect).Where("e.business_id = ?", bid).
		Order("e.status = 'cancelled', e.starts_at DESC").Limit(200).Scan(&rows).Error; err != nil {
		fail(c, err)
		return
	}
	if rows == nil {
		rows = []Event{}
	}
	response.OK(c, rows)
}

// GET /events/:id
func (h *Handler) Get(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		notFound(c)
		return
	}
	ev, err := h.load(h.tx(c), bid, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		notFound(c)
		return
	} else if err != nil {
		fail(c, err)
		return
	}
	response.OK(c, ev)
}

type typeInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Price       *int64  `json:"price"` // kobo
	Quantity    *int    `json:"quantity"`
	SortOrder   *int    `json:"sort_order"`
	IsActive    *bool   `json:"is_active"`
}

type eventInput struct {
	Title       *string     `json:"title"`
	Description *string     `json:"description"`
	Venue       *string     `json:"venue"`
	StartsAt    *time.Time  `json:"starts_at"`
	EndsAt      *time.Time  `json:"ends_at"`
	SalesEndAt  *time.Time  `json:"sales_end_at"`
	ClearEnd    bool        `json:"clear_ends_at"`
	ClearSales  bool        `json:"clear_sales_end_at"`
	MaxPerOrder *int        `json:"max_per_order"`
	FeeMode     *string     `json:"fee_mode"`     // absorb | pass_on
	Status      *string     `json:"status"`       // published | cancelled | draft
	TicketTypes []typeInput `json:"ticket_types"` // create only
}

func checkType(t typeInput, creating bool) error {
	if creating && (t.Name == nil || t.Price == nil || t.Quantity == nil) {
		return usererr.Field("ticket_types", "Give each ticket type a name, price and number available.", nil)
	}
	if t.Name != nil && (len(strings.TrimSpace(*t.Name)) == 0 || len(*t.Name) > 80) {
		return usererr.Field("name", "Name each ticket type, e.g. Regular or VIP (up to 80 characters).", nil)
	}
	if t.Price != nil && (*t.Price < 0 || (*t.Price > 0 && *t.Price < rules.MinPaidPriceKobo) || *t.Price > 100_000_000_00) {
		return usererr.Field("price", "Set the price to 0 for a free ticket, or at least ₦500.", nil)
	}
	if t.Quantity != nil && (*t.Quantity < 1 || *t.Quantity > 100000) {
		return usererr.Field("quantity", "Set how many tickets are available (1 to 100,000).", nil)
	}
	if t.Description != nil && len(*t.Description) > 255 {
		return usererr.Field("description", "Keep the ticket description under 255 characters.", nil)
	}
	return nil
}

func checkEvent(in eventInput, creating bool) error {
	if creating && (in.Title == nil || in.Venue == nil || in.StartsAt == nil) {
		return usererr.WithMessage(usererr.CodeValidationFailed, "Enter the event name, venue, date and time.", nil)
	}
	if in.Title != nil && (len(strings.TrimSpace(*in.Title)) == 0 || len(*in.Title) > 160) {
		return usererr.Field("title", "Enter the event name (up to 160 characters).", nil)
	}
	if in.Venue != nil && (len(strings.TrimSpace(*in.Venue)) == 0 || len(*in.Venue) > 255) {
		return usererr.Field("venue", "Enter where the event holds.", nil)
	}
	if in.Description != nil && len(*in.Description) > 5000 {
		return usererr.Field("description", "Keep the description under 5,000 characters.", nil)
	}
	if in.MaxPerOrder != nil && (*in.MaxPerOrder < 1 || *in.MaxPerOrder > 50) {
		return usererr.Field("max_per_order", "Allow between 1 and 50 tickets per order.", nil)
	}
	if in.FeeMode != nil && !rules.ValidFeeMode(*in.FeeMode) {
		return usererr.Field("fee_mode", "Choose who pays the fees: you, or the buyer.", nil)
	}
	if creating && in.StartsAt.Before(time.Now()) {
		return usererr.Field("starts_at", "The event must start in the future.", nil)
	}
	return nil
}

// POST /events (owner) — a draft with its ticket types.
func (h *Handler) Create(c *gin.Context) {
	bid, uid := ids(c)
	var in eventInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if err := checkEvent(in, true); err != nil {
		response.Err(c, err)
		return
	}
	if len(in.TicketTypes) == 0 || len(in.TicketTypes) > 20 {
		response.Err(c, usererr.Field("ticket_types", "Add between 1 and 20 ticket types.", nil))
		return
	}
	for _, t := range in.TicketTypes {
		if err := checkType(t, true); err != nil {
			response.Err(c, err)
			return
		}
	}
	if in.EndsAt != nil && in.EndsAt.Before(*in.StartsAt) {
		response.Err(c, usererr.Field("ends_at", "The event must end after it starts.", nil))
		return
	}
	db := h.tx(c)
	perOrder := 10
	if in.MaxPerOrder != nil {
		perOrder = *in.MaxPerOrder
	}
	feeMode := rules.FeesAbsorbed
	if in.FeeMode != nil {
		feeMode = *in.FeeMode
	}
	// gorm cannot scan a single UUID column into a bare uuid.UUID (it is an
	// array type), so the new ID is read through a struct.
	var ret struct{ ID uuid.UUID }
	var id uuid.UUID
	for attempt := 0; attempt < 5 && id == uuid.Nil; attempt++ {
		slug, err := rules.Slug(*in.Title)
		if err != nil {
			fail(c, err)
			return
		}
		if err := db.Raw(`INSERT INTO events (business_id, slug, title, description, venue, starts_at, ends_at, sales_end_at, max_per_order, fee_mode, created_by)
			VALUES (?, ?, ?, nullif(?, ''), ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (slug) DO NOTHING RETURNING id`,
			bid, slug, strings.TrimSpace(*in.Title), strings.TrimSpace(deref(in.Description)), strings.TrimSpace(*in.Venue),
			in.StartsAt, in.EndsAt, in.SalesEndAt, perOrder, feeMode, uid).Scan(&ret).Error; err != nil {
			fail(c, err)
			return
		}
		id = ret.ID
	}
	if id == uuid.Nil {
		fail(c, errors.New("could not create a unique event link"))
		return
	}
	for i, t := range in.TicketTypes {
		if err := db.Exec(`INSERT INTO event_ticket_types (event_id, business_id, name, description, price, quantity, sort_order)
			VALUES (?, ?, ?, nullif(?, ''), ?, ?, ?)`, id, bid, strings.TrimSpace(*t.Name), strings.TrimSpace(deref(t.Description)),
			*t.Price, *t.Quantity, i).Error; err != nil {
			fail(c, err)
			return
		}
	}
	ev, err := h.load(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 201, "Event saved as a draft. Publish it to start selling tickets.", ev)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// PATCH /events/:id (owner) — edit details, publish or cancel.
func (h *Handler) Update(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		notFound(c)
		return
	}
	var in eventInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if err := checkEvent(in, false); err != nil {
		response.Err(c, err)
		return
	}
	db := h.tx(c)
	var cur struct {
		Status   string
		StartsAt time.Time
	}
	if err := db.Raw("SELECT status, starts_at FROM events WHERE id = ? AND business_id = ? FOR UPDATE", id, bid).Scan(&cur).Error; err != nil {
		fail(c, err)
		return
	}
	if cur.Status == "" {
		notFound(c)
		return
	}
	if cur.Status == "cancelled" {
		response.Err(c, usererr.WithMessage(usererr.CodeConflict, "This event was cancelled and can no longer be changed.", nil))
		return
	}
	set := map[string]any{"updated_at": time.Now()}
	if in.Title != nil {
		set["title"] = strings.TrimSpace(*in.Title)
	}
	if in.Description != nil {
		set["description"] = strings.TrimSpace(*in.Description)
	}
	if in.Venue != nil {
		set["venue"] = strings.TrimSpace(*in.Venue)
	}
	if in.StartsAt != nil {
		set["starts_at"] = *in.StartsAt
	}
	if in.EndsAt != nil {
		set["ends_at"] = *in.EndsAt
	}
	if in.ClearEnd {
		set["ends_at"] = nil
	}
	if in.SalesEndAt != nil {
		set["sales_end_at"] = *in.SalesEndAt
	}
	if in.ClearSales {
		set["sales_end_at"] = nil
	}
	if in.MaxPerOrder != nil {
		set["max_per_order"] = *in.MaxPerOrder
	}
	if in.FeeMode != nil {
		// Applies to new orders; people who already paid keep what they paid.
		set["fee_mode"] = *in.FeeMode
	}
	message := "Event updated."
	if in.Status != nil && *in.Status != cur.Status {
		switch *in.Status {
		case "published":
			var types struct{ Active, Paid int }
			if err := db.Raw(`SELECT count(*) FILTER (WHERE is_active) AS active, count(*) FILTER (WHERE is_active AND price > 0) AS paid
				FROM event_ticket_types WHERE event_id = ?`, id).Scan(&types).Error; err != nil {
				fail(c, err)
				return
			}
			if types.Active == 0 {
				response.Err(c, usererr.WithMessage(usererr.CodeConflict, "Add at least one ticket type before publishing.", nil))
				return
			}
			if types.Paid > 0 {
				// Register the bank account with Paystack now, so a problem
				// shows up for the owner rather than for a buyer.
				if _, err := h.svc.EnsureSubaccount(db, bid); err != nil {
					response.Err(c, err)
					return
				}
			}
			message = "Event published. Share the link to start selling tickets."
		case "cancelled":
			message = "Event cancelled. Ticket sales have stopped. Contact buyers about refunds."
		case "draft":
			var orders int64
			if err := db.Raw("SELECT count(*) FROM ticket_orders WHERE event_id = ?", id).Scan(&orders).Error; err != nil {
				fail(c, err)
				return
			}
			if orders > 0 {
				response.Err(c, usererr.WithMessage(usererr.CodeConflict, "People have already ordered tickets, so this event cannot go back to draft. Cancel it instead.", nil))
				return
			}
			message = "Event moved back to draft. The link no longer sells tickets."
		default:
			response.Err(c, usererr.Field("status", "Choose published, draft or cancelled.", nil))
			return
		}
		set["status"] = *in.Status
	}
	if err := db.Table("events").Where("id = ? AND business_id = ?", id, bid).Updates(set).Error; err != nil {
		if strings.Contains(err.Error(), "events_end_after_start") {
			response.Err(c, usererr.Field("ends_at", "The event must end after it starts.", err))
			return
		}
		fail(c, err)
		return
	}
	ev, err := h.load(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 200, message, ev)
}

// POST /events/:id/ticket-types (owner)
func (h *Handler) AddType(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		notFound(c)
		return
	}
	var in typeInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if err := checkType(in, true); err != nil {
		response.Err(c, err)
		return
	}
	db := h.tx(c)
	res := db.Exec(`INSERT INTO event_ticket_types (event_id, business_id, name, description, price, quantity, sort_order)
		SELECT e.id, e.business_id, ?, nullif(?, ''), ?, ?, coalesce((SELECT max(sort_order) + 1 FROM event_ticket_types WHERE event_id = e.id), 0)
		  FROM events e WHERE e.id = ? AND e.business_id = ? AND e.status <> 'cancelled'`,
		strings.TrimSpace(*in.Name), strings.TrimSpace(deref(in.Description)), *in.Price, *in.Quantity, id, bid)
	if res.Error != nil {
		fail(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		notFound(c)
		return
	}
	ev, err := h.load(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 201, "Ticket type added.", ev)
}

// PATCH /events/:id/ticket-types/:tid (owner). Price changes apply to new
// orders only; quantity cannot go below the tickets already sold or held.
func (h *Handler) UpdateType(c *gin.Context) {
	bid, _ := ids(c)
	id, err1 := uuid.Parse(c.Param("id"))
	tid, err2 := uuid.Parse(c.Param("tid"))
	if err1 != nil || err2 != nil {
		notFound(c)
		return
	}
	var in typeInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if err := checkType(in, false); err != nil {
		response.Err(c, err)
		return
	}
	set := map[string]any{"updated_at": time.Now()}
	if in.Name != nil {
		set["name"] = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		set["description"] = strings.TrimSpace(*in.Description)
	}
	if in.Price != nil {
		set["price"] = *in.Price
	}
	if in.Quantity != nil {
		set["quantity"] = *in.Quantity
	}
	if in.SortOrder != nil {
		set["sort_order"] = *in.SortOrder
	}
	if in.IsActive != nil {
		set["is_active"] = *in.IsActive
	}
	db := h.tx(c)
	res := db.Table("event_ticket_types").Where("id = ? AND event_id = ? AND business_id = ?", tid, id, bid).Updates(set)
	if res.Error != nil {
		if strings.Contains(res.Error.Error(), "ticket_type_capacity") {
			response.Err(c, usererr.Field("quantity", "You cannot set fewer tickets than have already been sold or are being paid for.", res.Error))
			return
		}
		fail(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		notFound(c)
		return
	}
	ev, err := h.load(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 200, "Ticket type updated.", ev)
}

// GET /events/:id/orders — paid orders, newest first.
func (h *Handler) Orders(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		notFound(c)
		return
	}
	var rows []struct {
		Reference  string     `json:"reference"`
		BuyerName  string     `json:"buyer_name"`
		BuyerEmail *string    `json:"buyer_email"`
		BuyerPhone *string    `json:"buyer_phone"`
		Tickets    int        `json:"tickets"`
		CheckedIn  int        `json:"checked_in"`
		Summary    string     `json:"summary"`
		Subtotal   int64      `json:"subtotal"`
		Total      int64      `json:"total"`
		BuyerFees  int64      `json:"buyer_fees"`
		YouGet     int64      `json:"business_gets"`
		PaidAt     *time.Time `json:"paid_at"`
		Channel    *string    `json:"channel"`
	}
	if err := h.tx(c).Raw(`
		SELECT o.reference, o.buyer_name, o.buyer_email, o.buyer_phone, o.subtotal, o.total, o.buyer_fees, o.business_gets AS you_get,
		       o.paid_at, o.paystack_channel AS channel,
		       (SELECT count(*) FROM tickets t WHERE t.order_id = o.id) AS tickets,
		       (SELECT count(*) FROM tickets t WHERE t.order_id = o.id AND t.status = 'used') AS checked_in,
		       (SELECT string_agg(i.quantity || ' × ' || i.type_name, ', ' ORDER BY i.unit_price DESC) FROM ticket_order_items i WHERE i.order_id = o.id) AS summary
		  FROM ticket_orders o
		 WHERE o.event_id = ? AND o.business_id = ? AND o.status = 'paid'
		 ORDER BY o.paid_at DESC LIMIT 5000`, id, bid).Scan(&rows).Error; err != nil {
		fail(c, err)
		return
	}
	response.OK(c, rows)
}

// POST /events/:id/check-in {code} — owner or staff at the door.
func (h *Handler) CheckIn(c *gin.Context) {
	bid, uid := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		notFound(c)
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	r, err := h.svc.CheckIn(h.tx(c), bid, id, uid, in.Code)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, r)
}

// ── Public ────────────────────────────────────────────────────────────────

// GET /public/events/:slug
func (h *Handler) PublicEvent(c *gin.Context) {
	ev, err := h.svc.PublicEvent(c.Request.Context(), c.Param("slug"))
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, ev)
}

// POST /public/events/:slug/orders
func (h *Handler) PublicOrder(c *gin.Context) {
	var in tickets.OrderInput
	// The rate limiter in front of this route may already have read the body;
	// ShouldBindBodyWith reuses its copy instead of finding an empty body.
	if err := c.ShouldBindBodyWith(&in, binding.JSON); err != nil {
		response.Err(c, err)
		return
	}
	out, err := h.svc.CreateOrder(c.Request.Context(), c.Param("slug"), in)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.Success(c, 201, "", out)
}

// POST /public/ticket-orders/:reference/confirm — after Paystack.
func (h *Handler) PublicConfirm(c *gin.Context) {
	status, token, err := h.svc.Confirm(c.Request.Context(), c.Param("reference"))
	if err != nil {
		response.Err(c, err)
		return
	}
	out := gin.H{"status": status}
	if token != "" {
		out["access_token"] = token
	}
	response.OK(c, out)
}

// GET /public/tickets/:token
func (h *Handler) PublicTickets(c *gin.Context) {
	t, err := h.svc.TicketsByToken(c.Request.Context(), c.Param("token"))
	if err != nil {
		response.Err(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	response.OK(c, t)
}
