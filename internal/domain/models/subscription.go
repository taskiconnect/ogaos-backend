// internal/domain/models/subscription.go
package models

import (
	"time"

	"github.com/google/uuid"
)

// Plan constants
const (
	PlanFree    = "free"
	PlanGrowth  = "growth"
	PlanPro     = "pro"
	PlanPremium = "premium"
	PlanCustom  = "custom"
)

// Deprecated: PlanLimits, PlanFeatures and the Price constants describe the
// packages as they were before the entitlement system. Enforcement and prices
// now come from the plans/features tables (internal/entitlement); these remain
// only so older code and tests compile.

// Plan prices in kobo (placeholders — update when decided)
const (
	PriceGrowthMonthly = 185000 // ₦1,850
	PricePropMonthly   = 450000 // ₦4,500
)

// Plan limits
var PlanLimits = map[string]PlanLimit{
	PlanFree: {
		MaxStaff:     2,
		MaxStores:    1,
		MaxProducts:  20,
		MaxCustomers: 50,
	},
	PlanGrowth: {
		MaxStaff:     5,
		MaxStores:    3,
		MaxProducts:  100,
		MaxCustomers: 500,
	},
	PlanPro: {
		MaxStaff:     10,
		MaxStores:    -1, // -1 = unlimited
		MaxProducts:  -1,
		MaxCustomers: -1,
	},
	PlanCustom: {
		MaxStaff:     -1,
		MaxStores:    -1,
		MaxProducts:  -1,
		MaxCustomers: -1,
	},
}

// PlanFeatures defines which features each plan unlocks
var PlanFeatures = map[string][]string{
	PlanFree:   {"digital_store", "sales", "products"},
	PlanGrowth: {"digital_store", "sales", "products", "ledger", "invoices", "debt_tracking", "customers_basic", "staff_management"},
	PlanPro:    {"digital_store", "sales", "products", "ledger", "invoices", "debt_tracking", "customers_basic", "staff_management", "recruitment", "stores", "identity_kyc", "public_profile", "expense_tracking", "custom_domain", "priority_support"},
	PlanCustom: {"*"},
}

type PlanLimit struct {
	MaxStaff     int
	MaxStores    int
	MaxProducts  int
	MaxCustomers int
}

type Subscription struct {
	ID                       uuid.UUID  `gorm:"type:uuid;primaryKey;default:uuid_generate_v4()" json:"id"`
	BusinessID               uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex" json:"business_id"`
	Plan                     string     `gorm:"size:20;not null;default:'free'" json:"plan"`
	Status                   string     `gorm:"size:20;not null;default:'active'" json:"status"` // active, expired, cancelled, grace_period
	PaystackSubscriptionCode *string    `gorm:"size:255" json:"-"`
	PaystackEmailToken       *string    `gorm:"size:255" json:"-"`
	CurrentPeriodStart       *time.Time `json:"current_period_start"`
	CurrentPeriodEnd         *time.Time `json:"current_period_end"`
	GracePeriodEndsAt        *time.Time `json:"grace_period_ends_at"`
	// Snapshot of limits at time of subscription
	MaxStaff     int       `gorm:"default:2" json:"max_staff"`
	MaxStores    int       `gorm:"default:1" json:"max_stores"`
	MaxProducts  int       `gorm:"default:20" json:"max_products"`
	MaxCustomers int       `gorm:"default:50" json:"max_customers"`
	CreatedAt    time.Time `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt    time.Time `gorm:"autoUpdateTime" json:"updated_at"`

	// Associations
	Business Business `gorm:"foreignKey:BusinessID" json:"-"`
}

// HasFeature checks if a subscription plan includes a given feature
func (s *Subscription) HasFeature(feature string) bool {
	features, ok := PlanFeatures[s.Plan]
	if !ok {
		return false
	}
	for _, f := range features {
		if f == "*" || f == feature {
			return true
		}
	}
	return false
}

// IsActive returns true if subscription is usable (active or in grace period)
func (s *Subscription) IsActive() bool {
	return s.ActiveAt(time.Now().UTC())
}

func (s *Subscription) ActiveAt(now time.Time) bool {
	if s.Status == "grace_period" {
		return s.GracePeriodEndsAt != nil && now.Before(*s.GracePeriodEndsAt)
	}
	if s.Status != "active" {
		return false
	}
	if s.Plan == PlanFree {
		return true
	}
	return s.CurrentPeriodEnd != nil && now.Before(*s.CurrentPeriodEnd)
}
