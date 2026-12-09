// Package entitlement decides what a business may use.
//
// Packages (plans), features and limits live in the database (see migration
// 000025). The API asks one question, "may this business use X?", through
// this package; no other code knows which plan includes what.
//
// Resolution rules, in order:
//  1. A subscription that is not active (expired, cancelled, past its grace
//     period) falls back to the Free package, so the dashboard and free tools
//     keep working.
//  2. The package's own features and limits apply.
//  3. Per-business grants (Custom packages, or extras) apply while the
//     subscription is active.
//  4. Per-business suspensions always apply.
//  5. Features that are not released yet ("coming_soon") or retired are never
//     usable, even when a package includes them.
//
// This file depends only on the standard library so the rules are unit tested
// without a database.
package entitlement

import (
	"sort"
	"time"
)

// Feature keys checked by the API. Keep in sync with the features table.
const (
	Dashboard       = "dashboard"
	BusinessReports = "business_reports"
	DigitalStore    = "digital_store"
	Sales           = "sales"
	Products        = "products"
	Customers       = "customers_basic"
	Invoices        = "invoices"
	DebtTracking    = "debt_tracking"
	Ledger          = "ledger"
	ExpenseTracking = "expense_tracking"
	StaffManagement = "staff_management"
	Stores          = "stores"
	Recruitment     = "recruitment"
	PublicProfile   = "public_profile"
	IdentityKYC     = "identity_kyc"
	CustomDomain    = "custom_domain"
	PrioritySupport = "priority_support"
	Attendance      = "attendance"
	RecurringFees   = "recurring_fees"
	EventTickets    = "event_tickets"
	Payroll         = "payroll"
	Loyalty         = "loyalty"
	WhatsApp        = "whatsapp"
	OnlineStore     = "online_store"

	LimitStaff            = "limit.staff"
	LimitStores           = "limit.stores"
	LimitProducts         = "limit.products"
	LimitCustomers        = "limit.customers"
	LimitSalesPerMonth    = "limit.sales_per_month"
	LimitProductsPerMonth = "limit.products_per_month"

	Unlimited = -1
)

const (
	KindFeature = "feature"
	KindLimit   = "limit"

	StatusAvailable  = "available"
	StatusComingSoon = "coming_soon"
	StatusRetired    = "retired"

	FreePlan   = "free"
	CustomPlan = "custom"
)

// Feature is one row of the catalogue.
type Feature struct {
	Key               string `json:"key"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	Category          string `json:"category"`
	Kind              string `json:"kind"`
	Status            string `json:"status"`
	AddonMonthlyPrice *int64 `json:"addon_monthly_price"` // kobo
	SortOrder         int    `json:"sort_order"`
}

// Plan is a package and what it includes. Includes maps a feature key to its
// limit (nil for plain features; -1 for unlimited).
type Plan struct {
	Code         string          `json:"code"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	MonthlyPrice int64           `json:"monthly_price"` // kobo
	IsPublic     bool            `json:"is_public"`
	IsCustom     bool            `json:"is_custom"`
	GraceDays    int             `json:"grace_days"`
	SortOrder    int             `json:"sort_order"`
	Includes     map[string]*int `json:"includes"`
}

// Catalog is the whole configuration, loaded together.
type Catalog struct {
	Features map[string]Feature
	Plans    map[string]Plan
}

// Override is a per-business entitlement row: a grant (Enabled), a
// suspension (Suspended), or a suspended grant.
type Override struct {
	FeatureKey   string `json:"feature_key"`
	Enabled      bool   `json:"enabled"`
	Suspended    bool   `json:"suspended"`
	LimitValue   *int   `json:"limit_value"`
	MonthlyPrice *int64 `json:"monthly_price"` // kobo
	Note         string `json:"note"`
}

// Subscription is the part of the subscriptions row the rules need.
type Subscription struct {
	Plan               string
	Status             string // active, grace_period, expired, cancelled
	CurrentPeriodEnd   *time.Time
	GracePeriodEndsAt  *time.Time
	CustomMonthlyPrice *int64
}

// ActiveAt mirrors models.Subscription.ActiveAt.
func (s Subscription) ActiveAt(now time.Time) bool {
	switch s.Status {
	case "grace_period":
		return s.GracePeriodEndsAt != nil && now.Before(*s.GracePeriodEndsAt)
	case "active":
		if s.Plan == FreePlan {
			return true
		}
		return s.CurrentPeriodEnd != nil && now.Before(*s.CurrentPeriodEnd)
	}
	return false
}

// Entitlements is the resolved answer for one business at one moment.
type Entitlements struct {
	Plan          string          `json:"plan"`           // the package the business holds
	EffectivePlan string          `json:"effective_plan"` // the package whose rules apply now
	Status        string          `json:"status"`
	Active        bool            `json:"active"`
	PeriodEnd     *time.Time      `json:"current_period_end"`
	Features      map[string]bool `json:"features"` // usable now
	Limits        map[string]int  `json:"limits"`   // -1 = unlimited; absent = no limit configured
	ComingSoon    []string        `json:"coming_soon"`
	Suspended     []string        `json:"suspended"`
}

// Has reports whether a feature is usable now.
func (e *Entitlements) Has(key string) bool { return e != nil && e.Features[key] }

// Limit returns the limit for key. ok is false when no limit is configured,
// which means "not limited".
func (e *Entitlements) Limit(key string) (value int, ok bool) {
	if e == nil {
		return 0, true
	}
	v, ok := e.Limits[key]
	return v, ok
}

// Resolve applies the rules described in the package comment.
func Resolve(cat Catalog, sub Subscription, overrides []Override, now time.Time) *Entitlements {
	if sub.Plan == "" {
		sub.Plan, sub.Status = FreePlan, "active"
	}
	active := sub.ActiveAt(now)
	effective := sub.Plan
	if !active {
		effective = FreePlan
	}

	granted := map[string]*int{}
	if p, ok := cat.Plans[effective]; ok {
		for k, v := range p.Includes {
			granted[k] = v
		}
	}

	var suspended []string
	for _, o := range overrides {
		_, fromPlan := granted[o.FeatureKey]
		grant := o.Enabled && active // grants only count while the subscription is active
		if o.Suspended {
			if fromPlan || grant {
				suspended = append(suspended, o.FeatureKey)
			}
			delete(granted, o.FeatureKey)
			continue
		}
		if grant {
			granted[o.FeatureKey] = o.LimitValue
		}
	}

	e := &Entitlements{
		Plan: sub.Plan, EffectivePlan: effective, Status: sub.Status, Active: active,
		PeriodEnd: sub.CurrentPeriodEnd, Features: map[string]bool{}, Limits: map[string]int{},
	}
	for key, limit := range granted {
		f, known := cat.Features[key]
		if !known {
			continue
		}
		switch f.Status {
		case StatusComingSoon:
			if f.Kind == KindFeature {
				e.ComingSoon = append(e.ComingSoon, key)
			}
			continue
		case StatusRetired:
			continue
		}
		if f.Kind == KindLimit {
			if limit == nil {
				e.Limits[key] = Unlimited
			} else {
				e.Limits[key] = *limit
			}
			continue
		}
		e.Features[key] = true
	}
	sort.Strings(e.ComingSoon)
	sort.Strings(suspended)
	e.Suspended = suspended
	return e
}

// MonthlyPrice is what a business pays per month for its package. Custom
// packages use the agreed price when set, otherwise the sum of the prices of
// their granted features.
func MonthlyPrice(cat Catalog, sub Subscription, overrides []Override) int64 {
	p, ok := cat.Plans[sub.Plan]
	if !ok {
		return 0
	}
	if !p.IsCustom {
		return p.MonthlyPrice
	}
	if sub.CustomMonthlyPrice != nil {
		return *sub.CustomMonthlyPrice
	}
	return SumFeaturePrices(cat, overrides)
}

// SumFeaturePrices totals the per-feature prices of enabled overrides, using
// the catalogue's suggested add-on price where no price was agreed.
func SumFeaturePrices(cat Catalog, overrides []Override) int64 {
	var total int64
	for _, o := range overrides {
		if !o.Enabled || o.Suspended {
			continue
		}
		switch {
		case o.MonthlyPrice != nil:
			total += *o.MonthlyPrice
		case cat.Features[o.FeatureKey].AddonMonthlyPrice != nil:
			total += *cat.Features[o.FeatureKey].AddonMonthlyPrice
		}
	}
	return total
}
