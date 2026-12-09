// Package entitlement exposes packages, features and per-business access.
package entitlement

import (
	"net/http"
	"sort"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/api/response"
	ent "ogaos-backend/internal/entitlement"
	"ogaos-backend/internal/pkg/usererr"
)

type Handler struct {
	db    *gorm.DB
	admin *ent.Admin
}

func NewHandler(db *gorm.DB) *Handler { return &Handler{db: db, admin: ent.NewAdmin(db)} }

// ── Business ──────────────────────────────────────────────────────────────────

// GET /api/v1/subscriptions/entitlements
// What the signed-in business can use now. The frontend uses this to show or
// hide features; the API enforces the same rules on every request.
func (h *Handler) Mine(c *gin.Context) {
	e, err := middleware.EntitlementsFor(c, h.db)
	if err != nil {
		response.Err(c, err)
		return
	}
	cat, err := ent.LoadCatalog(c.Request.Context(), h.db)
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}
	bid, _ := c.Get(middleware.ContextKeyBusinessID)
	businessUUID, _ := bid.(uuid.UUID)
	sub, ov, err := ent.LoadSubscription(c.Request.Context(), h.db, businessUUID)
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}
	names := map[string]string{}
	for k, f := range cat.Features {
		if f.Kind == ent.KindFeature {
			names[k] = f.Name
		}
	}
	response.OK(c, gin.H{
		"entitlements":  e,
		"plan_name":     cat.Plans[e.Plan].Name,
		"is_custom":     cat.Plans[e.Plan].IsCustom,
		"monthly_price": ent.MonthlyPrice(cat, sub, ov), // kobo; what renewal costs
		"feature_names": names,
	})
}

// PublicPlan is what the pricing page and checkout show.
type PublicPlan struct {
	Code         string         `json:"code"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	MonthlyPrice int64          `json:"monthly_price"` // kobo
	Purchasable  bool           `json:"purchasable"`
	IsCustom     bool           `json:"is_custom"`
	Features     []PlanFeature  `json:"features"`
	Limits       map[string]int `json:"limits"`
}

type PlanFeature struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	ComingSoon bool   `json:"coming_soon"`
}

// GET /api/v1/public/plans
func (h *Handler) PublicPlans(c *gin.Context) {
	cat, err := ent.LoadCatalog(c.Request.Context(), h.db)
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}
	view := ent.ViewOf(cat)
	out := []PublicPlan{}
	for _, p := range view.Plans {
		if !p.IsPublic && p.Code != ent.FreePlan && !p.IsCustom {
			continue // hidden packages (for example Premium before launch)
		}
		pp := PublicPlan{
			Code: p.Code, Name: p.Name, Description: p.Description, MonthlyPrice: p.MonthlyPrice,
			Purchasable: p.IsPublic && !p.IsCustom, IsCustom: p.IsCustom,
			Features: []PlanFeature{}, Limits: map[string]int{},
		}
		for _, f := range view.Features {
			v, ok := p.Includes[f.Key]
			if !ok || f.Status == ent.StatusRetired {
				continue
			}
			if f.Kind == ent.KindLimit {
				if v == nil {
					pp.Limits[f.Key] = ent.Unlimited
				} else {
					pp.Limits[f.Key] = *v
				}
				continue
			}
			pp.Features = append(pp.Features, PlanFeature{Key: f.Key, Name: f.Name, ComingSoon: f.Status == ent.StatusComingSoon})
		}
		out = append(out, pp)
	}
	c.Header("Cache-Control", "public, max-age=300")
	response.OK(c, out)
}

// ── Admin: catalogue ──────────────────────────────────────────────────────────

func actor(c *gin.Context) ent.Actor {
	if v, ok := c.Get(middleware.ContextKeyAdminID); ok {
		if id, ok := v.(uuid.UUID); ok {
			return ent.AdminActor(id)
		}
	}
	return ent.Actor{Type: "admin"}
}

// GET /admin/catalog
func (h *Handler) Catalog(c *gin.Context) {
	v, err := h.admin.Catalog(c.Request.Context())
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, v)
}

// PATCH /admin/catalog/features/:key
func (h *Handler) UpdateFeature(c *gin.Context) {
	var req ent.FeaturePatch
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	f, err := h.admin.UpdateFeature(c.Request.Context(), actor(c), c.Param("key"), req)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.Success(c, http.StatusOK, "Feature updated successfully.", f)
}

// PATCH /admin/catalog/plans/:code
func (h *Handler) UpdatePlan(c *gin.Context) {
	var req ent.PlanPatch
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	if err := h.admin.UpdatePlan(c.Request.Context(), actor(c), c.Param("code"), req); err != nil {
		response.Err(c, err)
		return
	}
	h.catalogAfter(c, "Package updated successfully.")
}

// PUT /admin/catalog/plans/:code/entitlements
func (h *Handler) SetPlanEntitlements(c *gin.Context) {
	var req struct {
		Items  []ent.PlanItem `json:"items"`
		Reason string         `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	if err := h.admin.SetPlanEntitlements(c.Request.Context(), actor(c), c.Param("code"), req.Items, req.Reason); err != nil {
		response.Err(c, err)
		return
	}
	h.catalogAfter(c, "Package features updated successfully.")
}

func (h *Handler) catalogAfter(c *gin.Context, msg string) {
	v, err := h.admin.Catalog(c.Request.Context())
	if err != nil {
		response.Err(c, err)
		return
	}
	response.Success(c, http.StatusOK, msg, v)
}

// GET /admin/catalog/history
func (h *Handler) CatalogHistory(c *gin.Context) {
	out, err := h.admin.History(c.Request.Context(), nil, 100)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, out)
}

// ── Admin: one business ───────────────────────────────────────────────────────

func businessID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "We could not find this business.", err))
		return uuid.Nil, false
	}
	return id, true
}

// GET /admin/businesses/:id/entitlements
func (h *Handler) Business(c *gin.Context) {
	id, ok := businessID(c)
	if !ok {
		return
	}
	v, err := h.admin.Business(c.Request.Context(), id)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, v)
}

// PUT /admin/businesses/:id/custom-subscription
func (h *Handler) ConfigureCustom(c *gin.Context) {
	id, ok := businessID(c)
	if !ok {
		return
	}
	var req ent.CustomRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	sort.Slice(req.Items, func(i, j int) bool { return req.Items[i].FeatureKey < req.Items[j].FeatureKey })
	v, err := h.admin.ConfigureCustom(c.Request.Context(), actor(c), id, req)
	if err != nil {
		response.Err(c, err)
		return
	}
	msg := "Custom package saved. The business can now pay for it from their subscription page."
	if req.ActivateNow {
		msg = "Custom package activated successfully."
	}
	response.Success(c, http.StatusOK, msg, v)
}

// PATCH /admin/businesses/:id/features/:key   { "suspended": true, "reason": "..." }
func (h *Handler) SetFeatureState(c *gin.Context) {
	id, ok := businessID(c)
	if !ok {
		return
	}
	var req struct {
		Suspended *bool  `json:"suspended" binding:"required"`
		Reason    string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	v, err := h.admin.SetFeatureState(c.Request.Context(), actor(c), id, c.Param("key"), *req.Suspended, req.Reason)
	if err != nil {
		response.Err(c, err)
		return
	}
	msg := "Feature reactivated successfully."
	if *req.Suspended {
		msg = "Feature suspended successfully."
	}
	response.Success(c, http.StatusOK, msg, v)
}

// GET /admin/businesses/:id/subscription-history
func (h *Handler) BusinessHistory(c *gin.Context) {
	id, ok := businessID(c)
	if !ok {
		return
	}
	out, err := h.admin.History(c.Request.Context(), &id, 100)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, out)
}
