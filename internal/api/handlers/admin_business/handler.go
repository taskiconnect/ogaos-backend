// internal/api/handlers/admin_business/handler.go
package admin_business

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"ogaos-backend/internal/api/response"
	"ogaos-backend/internal/entitlement"
	svc "ogaos-backend/internal/service/admin_business"
)

type Handler struct {
	service *svc.Service
}

func NewHandler(service *svc.Service) *Handler {
	return &Handler{service: service}
}

// GET /admin/businesses
func (h *Handler) List(c *gin.Context) {
	f := svc.ListFilters{
		Search:             c.Query("search"),
		Status:             c.Query("status"),
		Plan:               c.Query("plan"),
		SubscriptionStatus: c.Query("subscription_status"),
		Cursor:             c.Query("cursor"),
	}
	if v := c.Query("is_verified"); v != "" {
		b := v == "true"
		f.IsVerified = &b
	}
	if l := c.Query("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil {
			f.Limit = n
		}
	}

	items, next, err := h.service.List(f)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.CursorList(c, items, next)
}

// GET /admin/businesses/:id
func (h *Handler) Get(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "invalid business id")
		return
	}
	detail, err := h.service.Get(id)
	if err != nil {
		response.NotFoundErr(c, err)
		return
	}
	response.OK(c, detail)
}

// PATCH /admin/businesses/:id/verify
// Body: { "is_verified": true }
func (h *Handler) SetVerified(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "invalid business id")
		return
	}
	var req struct {
		IsVerified bool `json:"is_verified"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	if err := h.service.SetVerified(adminActor(c), id, req.IsVerified); err != nil {
		response.Err(c, err)
		return
	}
	if req.IsVerified {
		response.Message(c, "Business verified successfully.")
		return
	}
	response.Message(c, "Verification removed successfully.")
}

// POST /admin/businesses/:id/subscription/comp
// Body: { "plan": "growth", "duration_days": 30 }
func (h *Handler) CompSubscription(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "invalid business id")
		return
	}
	var req struct {
		Plan         string `json:"plan" binding:"required"`
		DurationDays int    `json:"duration_days" binding:"required"`
		Reason       string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	sub, err := h.service.CompSubscription(adminActor(c), id, req.Plan, req.DurationDays, req.Reason)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, sub)
}

// POST /admin/businesses/:id/subscription/extend
// Body: { "days": 14 }
func (h *Handler) ExtendSubscription(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "invalid business id")
		return
	}
	var req struct {
		Days   int    `json:"days" binding:"required"`
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}
	sub, err := h.service.ExtendSubscription(adminActor(c), id, req.Days, req.Reason)
	if err != nil {
		response.Err(c, err)
		return
	}
	response.OK(c, sub)
}

// POST /admin/businesses/:id/subscription/cancel
func (h *Handler) CancelSubscription(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "invalid business id")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req) // reason is optional; an empty body is fine
	if err := h.service.CancelSubscription(adminActor(c), id, req.Reason); err != nil {
		response.Err(c, err)
		return
	}
	response.Message(c, "subscription cancelled")
}

// adminActor identifies the signed-in platform admin for the audit log.
func adminActor(c *gin.Context) entitlement.Actor {
	if id, ok := c.Get("admin_id"); ok {
		if uid, ok := id.(uuid.UUID); ok {
			return entitlement.AdminActor(uid)
		}
	}
	return entitlement.Actor{Type: "admin"}
}
