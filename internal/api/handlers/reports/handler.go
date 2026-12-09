// Package reports serves the weekly and monthly business summaries.
// Summaries contain the business's finances, so only the owner can see them.
package reports

import (
	"encoding/json"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/api/response"
	"ogaos-backend/internal/pkg/usererr"
)

type Handler struct{ db *gorm.DB }

func NewHandler(db *gorm.DB) *Handler { return &Handler{db: db} }

// Item is one summary in the list.
type Item struct {
	ID          uuid.UUID `json:"id"`
	PeriodType  string    `json:"period_type"`
	PeriodStart string    `json:"period_start"`
	PeriodEnd   string    `json:"period_end"`
	Label       string    `json:"label"`
	SalesTotal  int64     `json:"sales_total"`
	SalesCount  int64     `json:"sales_count"`
	PrevTotal   int64     `json:"previous_sales_total"`
	IsFinal     bool      `json:"is_final"`
	Seen        bool      `json:"seen"`
	GeneratedAt time.Time `json:"generated_at"`
}

const itemSelect = `
	r.id, r.period_type, r.period_start::text AS period_start, r.period_end::text AS period_end,
	r.data->'period'->>'label' AS label,
	coalesce((r.data->'sales'->>'total')::bigint, 0) AS sales_total,
	coalesce((r.data->'sales'->>'count')::bigint, 0) AS sales_count,
	coalesce((r.data->'previous_sales'->>'total')::bigint, 0) AS prev_total,
	r.is_final, (s.user_id IS NOT NULL) AS seen, r.generated_at`

func ids(c *gin.Context) (business, user uuid.UUID) {
	b, _ := c.Get(middleware.ContextKeyBusinessID)
	u, _ := c.Get(middleware.ContextKeyUserID)
	business, _ = b.(uuid.UUID)
	user, _ = u.(uuid.UUID)
	return
}

// GET /api/v1/reports?type=weekly|monthly
func (h *Handler) List(c *gin.Context) {
	bid, uid := ids(c)
	q := h.db.WithContext(c.Request.Context()).Table("business_reports r").
		Select(itemSelect).
		Joins("LEFT JOIN business_report_seen s ON s.report_id = r.id AND s.user_id = ?", uid).
		Where("r.business_id = ?", bid).
		Order("r.period_end DESC, r.period_type").
		Limit(60)
	if t := c.Query("type"); t == "weekly" || t == "monthly" {
		q = q.Where("r.period_type = ?", t)
	}
	var out []Item
	if err := q.Scan(&out).Error; err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}
	if out == nil {
		out = []Item{}
	}
	response.OK(c, out)
}

// GET /api/v1/reports/latest-unseen
// The newest summary from the last 10 days this user has not been shown yet.
func (h *Handler) LatestUnseen(c *gin.Context) {
	bid, uid := ids(c)
	var out []Item
	err := h.db.WithContext(c.Request.Context()).Table("business_reports r").
		Select(itemSelect).
		Joins("LEFT JOIN business_report_seen s ON s.report_id = r.id AND s.user_id = ?", uid).
		Where("r.business_id = ? AND s.user_id IS NULL AND r.generated_at > now() - interval '10 days'", bid).
		Order("r.period_end DESC, CASE r.period_type WHEN 'monthly' THEN 0 ELSE 1 END").
		Limit(1).Scan(&out).Error
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}
	if len(out) == 0 {
		response.OK(c, nil)
		return
	}
	response.OK(c, out[0])
}

// GET /api/v1/reports/:id
func (h *Handler) Get(c *gin.Context) {
	bid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "We could not find this summary.", err))
		return
	}
	var row struct {
		ID          uuid.UUID
		Data        string
		IsFinal     bool
		GeneratedAt time.Time
	}
	res := h.db.WithContext(c.Request.Context()).Table("business_reports").
		Select("id, data::text AS data, is_final, generated_at").
		Where("id = ? AND business_id = ?", id, bid). // tenant isolation
		Limit(1).Scan(&row)
	if res.Error != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, res.Error))
		return
	}
	if res.RowsAffected == 0 {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "We could not find this summary.", nil))
		return
	}
	response.OK(c, gin.H{
		"id": row.ID, "is_final": row.IsFinal, "generated_at": row.GeneratedAt,
		"data": json.RawMessage(row.Data),
	})
}

// POST /api/v1/reports/:id/seen
func (h *Handler) MarkSeen(c *gin.Context) {
	bid, uid := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "We could not find this summary.", err))
		return
	}
	res := h.db.WithContext(c.Request.Context()).Exec(`
		INSERT INTO business_report_seen (report_id, user_id)
		SELECT id, ? FROM business_reports WHERE id = ? AND business_id = ?
		ON CONFLICT DO NOTHING`, uid, id, bid)
	if res.Error != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, res.Error))
		return
	}
	response.OK(c, gin.H{"seen": true})
}
