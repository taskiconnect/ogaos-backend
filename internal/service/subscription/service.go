package subscription

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ogaos-backend/internal/domain/models"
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

// getPlanPrice returns the monthly price in kobo.
func getPlanPrice(plan string) int64 {
	switch plan {
	case models.PlanGrowth:
		return models.PriceGrowthMonthly
	case models.PlanPro:
		return models.PricePropMonthly
	default:
		return 0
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
// customAmount remains in the signature for compatibility with existing callers.
// Custom plans require a quote and cannot be purchased through this method.
func (s *Service) InitiatePayment(
	businessID uuid.UUID,
	plan string,
	periodMonths int,
	couponCode *string,
	customAmount *int64,
) (map[string]interface{}, error) {
	if plan != models.PlanGrowth &&
		plan != models.PlanPro &&
		plan != models.PlanCustom {
		return nil, errors.New(
			"invalid plan: only growth, pro and custom are supported",
		)
	}

	if periodMonths < 1 || periodMonths > 12 {
		return nil, errors.New(
			"period_months must be between 1 and 12",
		)
	}

	if plan == models.PlanCustom {
		return nil, errors.New(
			"Contact support for a custom plan quote",
		)
	}

	basePrice := getPlanPrice(plan) * int64(periodMonths)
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
	if plan != models.PlanFree &&
		plan != models.PlanGrowth &&
		plan != models.PlanPro &&
		plan != models.PlanCustom {
		return nil, errors.New("invalid plan")
	}

	limits := models.PlanLimits[plan]
	if limits.MaxStaff == 0 {
		limits = models.PlanLimits[models.PlanPro]
	}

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

// AdminComp grants a plan for a fixed number of days without payment.
func (s *Service) AdminComp(
	businessID uuid.UUID,
	plan string,
	durationDays int,
) (*models.Subscription, error) {
	if plan != models.PlanFree &&
		plan != models.PlanGrowth &&
		plan != models.PlanPro &&
		plan != models.PlanCustom {
		return nil, errors.New("invalid plan")
	}

	if durationDays <= 0 {
		return nil, errors.New("duration_days must be positive")
	}

	limits := models.PlanLimits[plan]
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
		freeLimits := models.PlanLimits[models.PlanFree]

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
