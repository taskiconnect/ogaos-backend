package subscription

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ogaos-backend/internal/domain/models"
	"ogaos-backend/internal/entitlement"
	"ogaos-backend/internal/pkg/usererr"
	"ogaos-backend/internal/service/coupon"
)

type Service struct {
	db            *gorm.DB
	frontendURL   string
	couponService *coupon.Service
}

func NewService(
	db *gorm.DB,
	frontendURL string,
	couponSvc *coupon.Service,
) *Service {
	return &Service{
		db:            db,
		frontendURL:   frontendURL,
		couponService: couponSvc,
	}
}

// planPrice returns the monthly price (kobo) the business would pay for plan.
// Prices come from the plans table; a Custom package uses the price the admin
// configured for this business.
func (s *Service) planPrice(businessID uuid.UUID, plan string) (int64, error) {
	ctx := context.Background()
	cat, err := entitlement.LoadCatalog(ctx, s.db)
	if err != nil {
		return 0, err
	}
	p, ok := cat.Plans[plan]
	if !ok || plan == models.PlanFree {
		return 0, usererr.Field("plan", "Please choose a valid package.", nil)
	}
	if !p.IsCustom {
		if !p.IsPublic {
			return 0, usererr.WithMessage(usererr.CodeFeatureNotInPlan, "This package is not available to buy yet.", nil)
		}
		return p.MonthlyPrice, nil
	}
	sub, ov, err := entitlement.LoadSubscription(ctx, s.db, businessID)
	if err != nil {
		return 0, err
	}
	if sub.Plan != plan {
		return 0, usererr.WithMessage(usererr.CodePermissionDenied,
			"Custom packages are arranged by our sales team. Please contact us to get a quote.", nil)
	}
	price := entitlement.MonthlyPrice(cat, sub, ov)
	if price <= 0 {
		return 0, usererr.WithMessage(usererr.CodeConflict,
			"Your custom package does not have a price yet. Please contact OgaOS support.", nil)
	}
	return price, nil
}

// knownPlan reports whether plan exists in the catalogue.
func (s *Service) knownPlan(plan string) bool {
	cat, err := entitlement.LoadCatalog(context.Background(), s.db)
	if err != nil {
		return false
	}
	_, ok := cat.Plans[plan]
	return ok
}

// snapshotLimits keeps the legacy max_* columns in step with the catalogue
// (they are informational; enforcement reads the catalogue).
func (s *Service) snapshotLimits(plan string) models.PlanLimit {
	l := models.PlanLimit{MaxStaff: -1, MaxStores: -1, MaxProducts: -1, MaxCustomers: -1}
	cat, err := entitlement.LoadCatalog(context.Background(), s.db)
	if err != nil {
		return l
	}
	inc := cat.Plans[plan].Includes
	get := func(key string) int {
		if v, ok := inc[key]; ok && v != nil {
			return *v
		}
		return -1
	}
	return models.PlanLimit{
		MaxStaff: get(entitlement.LimitStaff), MaxStores: get(entitlement.LimitStores),
		MaxProducts: get(entitlement.LimitProducts), MaxCustomers: get(entitlement.LimitCustomers),
	}
}

// FindPendingByReference finds a pending subscription by payment reference.
func (s *Service) FindPendingByReference(
	reference string,
) (*models.PendingSubscription, error) {
	var pending models.PendingSubscription

	if err := s.db.
		Where("reference = ?", reference).
		First(&pending).Error; err != nil {
		return nil, err
	}

	return &pending, nil
}

// InitiatePayment prepares a subscription payment.
//
// customAmount remains in the signature for compatibility and is ignored: the
// price always comes from the server (the plans table, or the Custom package an
// admin configured for this business).
func (s *Service) InitiatePayment(
	businessID uuid.UUID,
	plan string,
	periodMonths int,
	couponCode *string,
	customAmount *int64,
) (map[string]interface{}, error) {
	if periodMonths < 1 || periodMonths > 12 {
		return nil, usererr.Field("period_months", "Choose a billing period of 1 to 12 months.", nil)
	}

	monthly, err := s.planPrice(businessID, plan)
	if err != nil {
		return nil, err
	}
	basePrice := monthly * int64(periodMonths)
	finalAmount := basePrice

	var couponData map[string]interface{}

	if couponCode != nil && *couponCode != "" {
		var err error

		couponData, err = s.couponService.ValidateForPlan(
			*couponCode,
			plan,
			basePrice,
		)
		if err != nil {
			return nil, err
		}

		finalAmount = couponData["final_amount"].(int64)
	}

	reference := fmt.Sprintf(
		"sub_%s_%d_%s",
		businessID.String()[:8],
		time.Now().UnixNano()/1e6,
		uuid.NewString()[:8],
	)

	// A full discount activates the subscription without a gateway payment.
	if finalAmount == 0 {
		sub, err := s.Activate(
			businessID,
			plan,
			reference,
			periodMonths,
		)
		if err != nil {
			return nil, err
		}

		if err := entitlement.Audit(s.db, entitlement.Actor{Type: "business"}, &businessID, plan,
			"coupon_activated", "Full-discount coupon", nil,
			map[string]any{"plan": plan, "period_months": periodMonths, "current_period_end": sub.CurrentPeriodEnd}); err != nil {
			return nil, err
		}

		if couponCode != nil && *couponCode != "" {
			var c models.Coupon

			if err := s.db.
				Where("code = ?", *couponCode).
				First(&c).Error; err == nil {
				discount := basePrice - finalAmount

				if err := s.couponService.Redeem(
					c.ID,
					businessID,
					sub.ID,
					plan,
					basePrice,
					discount,
					finalAmount,
					reference,
					"coupon_100",
					"",
					"",
				); err != nil {
					return nil, err
				}
			}
		}

		return map[string]interface{}{
			"reference":     reference,
			"amount":        0,
			"plan":          plan,
			"period_months": periodMonths,
			"coupon":        couponData,
			"activated":     true,
			"message": "Subscription activated successfully " +
				"with 100% discount",
		}, nil
	}

	pending := models.PendingSubscription{
		BusinessID:     businessID,
		Reference:      reference,
		Plan:           plan,
		PeriodMonths:   periodMonths,
		OriginalAmount: basePrice,
		FinalAmount:    finalAmount,
		CouponCode:     couponCode,
		Status:         "pending",
		ExpiresAt:      time.Now().Add(45 * time.Minute),
	}

	// Use the supplied database handle. During an idempotent request, this
	// is already the transaction owned by the middleware. Starting another
	// transaction with Begin() here causes "invalid transaction".
	//
	// The middleware owns commit and rollback for that request.
	if err := s.db.Create(&pending).Error; err != nil {
		return nil, fmt.Errorf(
			"failed to create pending subscription: %w",
			err,
		)
	}

	return map[string]interface{}{
		"reference":     reference,
		"amount":        finalAmount,
		"plan":          plan,
		"period_months": periodMonths,
		"coupon":        couponData,
		"needs_payment": true,
	}, nil
}

// ActivateFromSuccessfulPayment activates a subscription after verified payment.
func (s *Service) ActivateFromSuccessfulPayment(
	reference string,
) (*models.Subscription, error) {
	var result *models.Subscription

	err := s.db.Transaction(func(tx *gorm.DB) error {
		var pending models.PendingSubscription

		if err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("reference = ?", reference).
			First(&pending).Error; err != nil {
			return err
		}

		if err := tx.Exec(
			"SELECT id FROM businesses WHERE id = ? FOR UPDATE",
			pending.BusinessID,
		).Error; err != nil {
			return err
		}

		if pending.Status == "completed" {
			var sub models.Subscription

			err := tx.
				Where("business_id = ?", pending.BusinessID).
				First(&sub).Error

			result = &sub
			return err
		}

		serviceCopy := *s
		serviceCopy.db = tx

		sub, err := serviceCopy.Activate(
			pending.BusinessID,
			pending.Plan,
			reference,
			pending.PeriodMonths,
		)
		if err != nil {
			return err
		}

		if err := tx.
			Model(&pending).
			Update("status", "completed").Error; err != nil {
			return err
		}

		if err := entitlement.Audit(tx, entitlement.SystemActor, &pending.BusinessID, pending.Plan,
			"payment_activated", "Verified payment "+reference, nil,
			map[string]any{"plan": pending.Plan, "period_months": pending.PeriodMonths,
				"amount": pending.FinalAmount, "current_period_end": sub.CurrentPeriodEnd}); err != nil {
			return err
		}

		if pending.CouponCode != nil && *pending.CouponCode != "" {
			var c models.Coupon

			if err := tx.
				Where("code = ?", *pending.CouponCode).
				First(&c).Error; err != nil {
				return err
			}

			if err := s.couponService.WithDB(tx).Redeem(
				c.ID,
				pending.BusinessID,
				sub.ID,
				pending.Plan,
				pending.OriginalAmount,
				pending.OriginalAmount-pending.FinalAmount,
				pending.FinalAmount,
				reference,
				"paystack",
				"",
				"",
			); err != nil {
				return err
			}
		}

		result = sub
		return nil
	})

	return result, err
}

func (s *Service) MarkPaymentFailed(reference string) error {
	return s.db.
		Model(&models.PendingSubscription{}).
		Where(
			"reference = ? AND status = ?",
			reference,
			"pending",
		).
		Update("status", "failed").Error
}

func (s *Service) CleanupOldPending() error {
	return s.db.
		Where(
			"status = ? AND expires_at < ?",
			"pending",
			time.Now().Add(-24*time.Hour),
		).
		Delete(&models.PendingSubscription{}).Error
}

func (s *Service) Get(
	businessID uuid.UUID,
) (*models.Subscription, error) {
	var sub models.Subscription

	if err := s.db.
		Where("business_id = ?", businessID).
		First(&sub).Error; err != nil {
		return nil, errors.New("subscription not found")
	}

	return &sub, nil
}

func (s *Service) Activate(
	businessID uuid.UUID,
	plan string,
	paystackRef string,
	periodMonths int,
) (*models.Subscription, error) {
	if !s.knownPlan(plan) {
		return nil, errors.New("invalid plan")
	}

	limits := s.snapshotLimits(plan)

	nowT := time.Now().UTC()
	renewsAt := nowT.AddDate(0, periodMonths, 0)

	var sub models.Subscription

	err := s.db.
		Where("business_id = ?", businessID).
		First(&sub).Error

	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}

		sub = models.Subscription{
			BusinessID:               businessID,
			Plan:                     plan,
			Status:                   "active",
			CurrentPeriodStart:       &nowT,
			CurrentPeriodEnd:         &renewsAt,
			MaxStaff:                 limits.MaxStaff,
			MaxStores:                limits.MaxStores,
			MaxProducts:              limits.MaxProducts,
			MaxCustomers:             limits.MaxCustomers,
			PaystackSubscriptionCode: &paystackRef,
		}

		return &sub, s.db.Create(&sub).Error
	}

	// Leaving a Custom package for a standard one: its per-business grants
	// must not carry over as free extras. Suspensions stay.
	if sub.Plan == models.PlanCustom && plan != models.PlanCustom {
		if err := s.clearCustomGrants(businessID); err != nil {
			return nil, err
		}
	}

	if sub.Plan == plan &&
		sub.IsActive() &&
		sub.CurrentPeriodEnd != nil {
		renewsAt = sub.CurrentPeriodEnd.AddDate(
			0,
			periodMonths,
			0,
		)
	}

	err = s.db.Model(&sub).Updates(map[string]interface{}{
		"plan":                       plan,
		"status":                     "active",
		"current_period_start":       &nowT,
		"current_period_end":         &renewsAt,
		"max_staff":                  limits.MaxStaff,
		"max_stores":                 limits.MaxStores,
		"max_products":               limits.MaxProducts,
		"max_customers":              limits.MaxCustomers,
		"paystack_subscription_code": paystackRef,
	}).Error
	if err != nil {
		return nil, err
	}

	return s.Get(businessID)
}

// clearCustomGrants removes a Custom package's per-business grants (keeping
// suspensions) when the business moves to a standard package.
func (s *Service) clearCustomGrants(businessID uuid.UUID) error {
	if err := s.db.Exec("DELETE FROM business_entitlements WHERE business_id = ? AND enabled AND NOT suspended", businessID).Error; err != nil {
		return err
	}
	return s.db.Exec("UPDATE business_entitlements SET enabled = false, limit_value = NULL, monthly_price = NULL WHERE business_id = ? AND suspended", businessID).Error
}

// AdminComp grants a plan for a fixed number of days without payment.
func (s *Service) AdminComp(
	businessID uuid.UUID,
	plan string,
	durationDays int,
) (*models.Subscription, error) {
	if !s.knownPlan(plan) {
		return nil, errors.New("invalid plan")
	}

	if durationDays <= 0 {
		return nil, errors.New("duration_days must be positive")
	}

	limits := s.snapshotLimits(plan)
	nowT := time.Now()
	periodEnd := nowT.AddDate(0, 0, durationDays)

	ref := fmt.Sprintf(
		"admin_comp_%d",
		nowT.UnixNano()/1e6,
	)

	var sub models.Subscription

	err := s.db.
		Where("business_id = ?", businessID).
		First(&sub).Error

	if err != nil {
		sub = models.Subscription{
			BusinessID:               businessID,
			Plan:                     plan,
			Status:                   "active",
			CurrentPeriodStart:       &nowT,
			CurrentPeriodEnd:         &periodEnd,
			MaxStaff:                 limits.MaxStaff,
			MaxStores:                limits.MaxStores,
			MaxProducts:              limits.MaxProducts,
			MaxCustomers:             limits.MaxCustomers,
			PaystackSubscriptionCode: &ref,
		}

		return &sub, s.db.Create(&sub).Error
	}

	if sub.Plan == models.PlanCustom && plan != models.PlanCustom {
		if err := s.clearCustomGrants(businessID); err != nil {
			return nil, err
		}
	}

	updates := map[string]interface{}{
		"plan":                       plan,
		"status":                     "active",
		"current_period_start":       &nowT,
		"current_period_end":         &periodEnd,
		"max_staff":                  limits.MaxStaff,
		"max_stores":                 limits.MaxStores,
		"max_products":               limits.MaxProducts,
		"max_customers":              limits.MaxCustomers,
		"paystack_subscription_code": ref,
	}

	if err := s.db.Model(&sub).Updates(updates).Error; err != nil {
		return nil, err
	}

	return &sub, nil
}

// AdminExtend extends from the later of now or the current period end.
func (s *Service) AdminExtend(
	businessID uuid.UUID,
	days int,
) (*models.Subscription, error) {
	if days <= 0 {
		return nil, errors.New("days must be positive")
	}

	var sub models.Subscription

	if err := s.db.
		Where("business_id = ?", businessID).
		First(&sub).Error; err != nil {
		return nil, errors.New("subscription not found")
	}

	base := time.Now()

	if sub.CurrentPeriodEnd != nil &&
		sub.CurrentPeriodEnd.After(base) {
		base = *sub.CurrentPeriodEnd
	}

	newEnd := base.AddDate(0, 0, days)

	updates := map[string]interface{}{
		"current_period_end": &newEnd,
		"status":             "active",
	}

	if err := s.db.Model(&sub).Updates(updates).Error; err != nil {
		return nil, err
	}

	sub.CurrentPeriodEnd = &newEnd
	sub.Status = "active"

	return &sub, nil
}

func (s *Service) Cancel(
	businessID uuid.UUID,
	downgradeNow bool,
) error {
	var sub models.Subscription

	if err := s.db.
		Where("business_id = ?", businessID).
		First(&sub).Error; err != nil {
		return errors.New("subscription not found")
	}

	if downgradeNow {
		freeLimits := s.snapshotLimits(models.PlanFree)

		return s.db.Model(&sub).Updates(map[string]interface{}{
			"plan":          models.PlanFree,
			"status":        "active",
			"max_staff":     freeLimits.MaxStaff,
			"max_stores":    freeLimits.MaxStores,
			"max_products":  freeLimits.MaxProducts,
			"max_customers": freeLimits.MaxCustomers,
		}).Error
	}

	return s.db.
		Model(&sub).
		Update("status", "cancelled").Error
}

// ExpireOverdue is retained for compatibility.
// Scheduled expiry processing is handled by the platform worker.
func (s *Service) ExpireOverdue() error {
	return nil
}

// SendExpiryReminders is retained for compatibility.
// Scheduled reminders are handled by the platform worker.
func (s *Service) SendExpiryReminders() {}

func (s *Service) Database() *gorm.DB {
	return s.db
}

// WithDB returns a service using the supplied database or transaction handle.
func (s *Service) WithDB(db *gorm.DB) *Service {
	serviceCopy := *s
	serviceCopy.db = db

	if s.couponService != nil {
		serviceCopy.couponService = s.couponService.WithDB(db)
	}

	return &serviceCopy
}
