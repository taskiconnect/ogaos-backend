package subscription

import (
	"errors"
	"net/http"
	"ogaos-backend/internal/pkg/requestdb"

	"github.com/gin-gonic/gin"

	"ogaos-backend/internal/api/handlers/shared"
	"ogaos-backend/internal/api/response"
	pkgPaystack "ogaos-backend/internal/external/paystack"
	"ogaos-backend/internal/pkg/usererr"
	"ogaos-backend/internal/service/coupon"
	"ogaos-backend/internal/service/subscription"
)

type Handler struct {
	subscriptionService *subscription.Service
	couponService       *coupon.Service
	paystackClient      *pkgPaystack.Client
	frontendURL         string
}

func NewHandler(sub *subscription.Service, couponSvc *coupon.Service, paystack *pkgPaystack.Client, frontendURL string) *Handler {
	return &Handler{
		subscriptionService: sub,
		couponService:       couponSvc,
		paystackClient:      paystack,
		frontendURL:         frontendURL,
	}
}

func (h *Handler) Get(c *gin.Context) {
	businessID := shared.MustBusinessID(c)
	sub, err := h.subscriptionService.WithDB(requestdb.Get(c, h.subscriptionService.Database())).Get(businessID)
	if err != nil {
		response.NotFound(c, "subscription not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": sub})
}

func (h *Handler) ValidateCoupon(c *gin.Context) {
	var req struct {
		Plan           string `json:"plan" binding:"required"`
		PeriodMonths   int    `json:"period_months" binding:"required,min=1"`
		CouponCode     string `json:"coupon_code" binding:"required"`
		OriginalAmount int64  `json:"original_amount" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}

	data, err := h.couponService.ValidateForPlan(req.CouponCode, req.Plan, req.OriginalAmount)
	if err != nil {
		response.BadRequestErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func (h *Handler) Initiate(c *gin.Context) {
	businessID := shared.MustBusinessID(c)
	email := c.MustGet("email").(string)

	var req struct {
		Plan         string  `json:"plan" binding:"required"`
		PeriodMonths int     `json:"period_months" binding:"required,min=1,max=12"`
		CouponCode   *string `json:"coupon_code"`
		CustomAmount *int64  `json:"custom_amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}

	// Custom packages can be paid for here once an admin has configured one for
	// this business; the service checks that and takes the price from the server.

	data, err := h.subscriptionService.WithDB(requestdb.Get(c, h.subscriptionService.Database())).InitiatePayment(
		businessID,
		req.Plan,
		req.PeriodMonths,
		req.CouponCode,
		req.CustomAmount,
	)
	if err != nil {
		response.BadRequestErr(c, err)
		return
	}

	if activated, _ := data["activated"].(bool); activated {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
		return
	}

	initReq := pkgPaystack.InitializeTransactionRequest{
		Email:     email,
		Amount:    data["amount"].(int64),
		Reference: data["reference"].(string),
		Callback:  h.frontendURL + "/dashboard/subscription/callback?reference=" + data["reference"].(string),
		Metadata: map[string]interface{}{
			"business_id":   businessID.String(),
			"plan":          req.Plan,
			"period_months": req.PeriodMonths,
			"type":          "subscription_upgrade",
		},
	}

	paystackResp, err := h.paystackClient.InitializeTransaction(initReq)
	if err != nil {
		// Nothing was charged: initialising only creates a checkout page.
		e := usererr.Provider("paystack", err)
		e.Message = "We could not start your payment right now. Please try again shortly."
		response.Err(c, e)
		return
	}

	data["paystack_authorization_url"] = paystackResp.Data.AuthorizationURL

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Continue to the secure payment page to complete your payment.",
		"data":    data,
	})
}

// Verify is called by the frontend after Paystack redirects back.
// It confirms the charge with Paystack directly and activates the subscription.
// This is a safe fallback for when the webhook hasn't fired yet.
// ActivateFromSuccessfulPayment is idempotent so calling it twice is harmless.
func (h *Handler) Verify(c *gin.Context) {
	businessID := shared.MustBusinessID(c)

	var req struct {
		Reference string `json:"reference" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequestErr(c, err)
		return
	}

	// 1. Ensure the pending record exists and belongs to this business.
	//    This prevents one user activating another's subscription.
	pending, err := h.subscriptionService.WithDB(requestdb.Get(c, h.subscriptionService.Database())).FindPendingByReference(req.Reference)
	if err != nil {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound,
			"We could not find this payment. Please contact support with your payment reference.", err))
		return
	}
	if pending.BusinessID != businessID {
		response.Err(c, usererr.WithMessage(usererr.CodePermissionDenied,
			"This payment does not belong to your account.", nil))
		return
	}

	// 2. Ask Paystack whether the charge actually succeeded.
	//    Never report "failed" unless Paystack says so: an unreachable provider
	//    or an in-flight charge means the outcome is still unknown.
	txn, err := h.paystackClient.VerifyTransaction(req.Reference)
	if err != nil {
		e := usererr.New(usererr.CodePaymentPending, err)
		e.Provider = "paystack"
		e.Retryable = true
		response.Err(c, e)
		return
	}
	if txn.Data.Status != "success" {
		response.Err(c, paymentStatusError(txn.Data.Status))
		return
	}

	// 3. Activate the subscription. Safe to call even if webhook already did it.
	//    The money is confirmed at this point, so a failure here must not read
	//    as a failed payment: the webhook or a retry will finish activation.
	sub, err := h.subscriptionService.WithDB(requestdb.Get(c, h.subscriptionService.Database())).ActivateFromSuccessfulPayment(req.Reference)
	if err != nil {
		response.Err(c, usererr.New(usererr.CodePaymentReceived, err).WithDetail("subscription activation after confirmed payment"))
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": sub})
}

// paymentStatusError maps a Paystack transaction status to what the user is
// told. Only statuses that are final failures say "failed".
func paymentStatusError(status string) *usererr.Error {
	cause := errors.New("paystack transaction status: " + status)
	switch status {
	case "failed", "reversed":
		return usererr.New(usererr.CodePaymentFailed, cause)
	case "abandoned":
		return usererr.WithMessage(usererr.CodePaymentFailed,
			"Your payment was not completed. Please try again.", cause)
	default: // ongoing, pending, processing, queued, or anything new
		return usererr.New(usererr.CodePaymentPending, cause)
	}
}
