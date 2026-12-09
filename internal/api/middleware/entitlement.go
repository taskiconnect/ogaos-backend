package middleware

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/entitlement"
	apperr "ogaos-backend/internal/pkg/errors"
	"ogaos-backend/internal/pkg/requestdb"
	"ogaos-backend/internal/pkg/usererr"
)

const ctxEntitlements = "ogaos.entitlements"

// EntitlementsFor resolves (once per request) what the current business may
// use. Handlers can call it too instead of re-querying.
func EntitlementsFor(c *gin.Context, db *gorm.DB) (*entitlement.Entitlements, error) {
	if v, ok := c.Get(ctxEntitlements); ok {
		return v.(*entitlement.Entitlements), nil
	}
	bid, ok := c.Get(ContextKeyBusinessID)
	if !ok {
		return nil, usererr.New(usererr.CodeAuthRequired, nil)
	}
	businessID, ok := bid.(uuid.UUID)
	if !ok {
		return nil, usererr.New(usererr.CodeSessionExpired, nil)
	}
	e, err := entitlement.For(c.Request.Context(), requestdb.Get(c, db), businessID)
	if err != nil {
		return nil, usererr.New(usererr.CodeServiceUnavailable, err)
	}
	c.Set(ctxEntitlements, e)
	return e, nil
}

// RequireFeature lets the request through only if the business's package
// includes the feature and the feature is usable now. This is the only place
// routes are gated by package; the frontend's hiding of menu items is
// convenience, not security.
func RequireFeature(db *gorm.DB, feature string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if isPlatform, _ := c.Get(ContextKeyIsPlatform); isPlatform == true {
			c.Next()
			return
		}
		e, err := EntitlementsFor(c, db)
		if err != nil {
			apperr.WriteError(c, err, 0)
			return
		}
		if e.Has(feature) {
			c.Next()
			return
		}
		cat, _ := entitlement.LoadCatalog(c.Request.Context(), db)
		apperr.WriteError(c, featureError(cat, e, feature), 0, map[string]any{
			"upgrade_required": true,
			"feature":          feature,
			"current_plan":     e.Plan,
			"required_plan":    cheapestPlanWith(cat, feature),
		})
	}
}

// SubscriptionGuard is the previous name of RequireFeature.
func SubscriptionGuard(db *gorm.DB, feature string) gin.HandlerFunc {
	return RequireFeature(db, feature)
}

func featureError(cat entitlement.Catalog, e *entitlement.Entitlements, feature string) *usererr.Error {
	name := cat.Features[feature].Name
	if name == "" {
		name = "This feature"
	}
	for _, s := range e.Suspended {
		if s == feature {
			return usererr.New(usererr.CodeFeatureSuspended, fmt.Errorf("feature %s suspended for business", feature))
		}
	}
	for _, s := range e.ComingSoon {
		if s == feature {
			return usererr.WithMessage(usererr.CodeFeatureComingSoon, name+" is coming soon. We will let you know when it is ready.", nil)
		}
	}
	// Their own package includes it but the subscription is no longer active.
	if !e.Active {
		if p, ok := cat.Plans[e.Plan]; ok {
			if _, included := p.Includes[feature]; included || p.IsCustom {
				return usererr.WithMessage(usererr.CodeSubscriptionExpired,
					"Your subscription has expired. Renew your package to use "+lowerFirst(name)+" again.", nil)
			}
		}
	}
	plan := cheapestPlanWith(cat, feature)
	msg := name + " is not available on your current package."
	if p, ok := cat.Plans[plan]; ok {
		msg += " Upgrade to " + p.Name + " to use it."
	}
	return usererr.WithMessage(usererr.CodeFeatureNotInPlan, msg, nil)
}

// cheapestPlanWith returns the cheapest package offered at checkout that
// includes the feature ("" if none does).
func cheapestPlanWith(cat entitlement.Catalog, feature string) string {
	var plans []entitlement.Plan
	for _, p := range cat.Plans {
		if _, ok := p.Includes[feature]; ok && p.IsPublic && !p.IsCustom {
			plans = append(plans, p)
		}
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].MonthlyPrice < plans[j].MonthlyPrice })
	if len(plans) == 0 {
		return ""
	}
	return plans[0].Code
}

func cheapestPlanWithLimitAbove(cat entitlement.Catalog, key string, current int) string {
	var plans []entitlement.Plan
	for _, p := range cat.Plans {
		v, ok := p.Includes[key]
		if !p.IsPublic || p.IsCustom || !ok {
			continue
		}
		if v == nil || *v == entitlement.Unlimited || *v > current {
			plans = append(plans, p)
		}
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].MonthlyPrice < plans[j].MonthlyPrice })
	if len(plans) == 0 {
		return ""
	}
	return plans[0].Code
}

type limitSpec struct {
	total   string // limit key for the running total ("" = none)
	monthly string // limit key for the per-month cap ("" = none)
	table   string
	active  bool // count only is_active rows
	label   string
}

var limitSpecs = map[string]limitSpec{
	"sales":     {monthly: entitlement.LimitSalesPerMonth, table: "sales", label: "sales"},
	"products":  {total: entitlement.LimitProducts, monthly: entitlement.LimitProductsPerMonth, table: "products", active: true, label: "products"},
	"staff":     {total: entitlement.LimitStaff, table: "business_users", active: true, label: "staff accounts"},
	"stores":    {total: entitlement.LimitStores, table: "stores", label: "store branches"},
	"customers": {total: entitlement.LimitCustomers, table: "customers", active: true, label: "customers"},
}

// LimitGuard checks the package's limits before a record is created.
func LimitGuard(db *gorm.DB, resource string) gin.HandlerFunc {
	spec, known := limitSpecs[resource]
	return func(c *gin.Context) {
		if isPlatform, _ := c.Get(ContextKeyIsPlatform); isPlatform == true || !known {
			c.Next()
			return
		}
		e, err := EntitlementsFor(c, db)
		if err != nil {
			apperr.WriteError(c, err, 0)
			return
		}
		businessID := c.MustGet(ContextKeyBusinessID)
		tx := requestdb.Get(c, db).WithContext(c.Request.Context())

		if spec.monthly != "" {
			if limit, ok := e.Limit(spec.monthly); ok && limit != entitlement.Unlimited {
				now := time.Now().UTC()
				start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
				resets := start.AddDate(0, 1, 0)
				q := tx.Table(spec.table).Where("business_id = ? AND created_at >= ?", businessID, start)
				if spec.active {
					q = q.Where("is_active = true")
				}
				var n int64
				if err := q.Count(&n).Error; err != nil {
					apperr.WriteError(c, usererr.New(usererr.CodeServiceUnavailable, err), 0)
					return
				}
				if int(n) >= limit {
					days := int(resets.Sub(now).Hours() / 24)
					cat, _ := entitlement.LoadCatalog(c.Request.Context(), db)
					msg := fmt.Sprintf("You have reached your limit of %d %s this month. Upgrade your package, or wait %d days for the limit to reset.",
						limit, spec.label, days)
					apperr.WriteError(c, usererr.WithMessage(usererr.CodePlanLimitReached, msg, nil), 0, map[string]any{
						"upgrade_required": true, "limit": limit, "current_count": n, "current_plan": e.Plan,
						"resets_at": resets.Format(time.RFC3339), "days_until_reset": days,
						"required_plan": cheapestPlanWithoutMonthlyCap(cat, spec.monthly),
					})
					return
				}
			}
		}

		if spec.total != "" {
			if limit, ok := e.Limit(spec.total); ok && limit != entitlement.Unlimited {
				q := tx.Table(spec.table).Where("business_id = ?", businessID)
				if spec.active {
					q = q.Where("is_active = true")
				}
				var n int64
				if err := q.Count(&n).Error; err != nil {
					apperr.WriteError(c, usererr.New(usererr.CodeServiceUnavailable, err), 0)
					return
				}
				if int(n) >= limit {
					cat, _ := entitlement.LoadCatalog(c.Request.Context(), db)
					msg := "Your package allows up to " + strconv.Itoa(limit) + " " + spec.label + ". Upgrade your package to add more."
					if limit == 0 {
						msg = "Your current package does not include " + spec.label + ". Upgrade your package to add them."
					}
					apperr.WriteError(c, usererr.WithMessage(usererr.CodePlanLimitReached, msg, nil), 0, map[string]any{
						"upgrade_required": true, "limit": limit, "current_count": n, "current_plan": e.Plan,
						"required_plan": cheapestPlanWithLimitAbove(cat, spec.total, limit),
					})
					return
				}
			}
		}
		c.Next()
	}
}

func cheapestPlanWithoutMonthlyCap(cat entitlement.Catalog, key string) string {
	var plans []entitlement.Plan
	for _, p := range cat.Plans {
		if _, capped := p.Includes[key]; p.IsPublic && !p.IsCustom && !capped {
			plans = append(plans, p)
		}
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].MonthlyPrice < plans[j].MonthlyPrice })
	if len(plans) == 0 {
		return ""
	}
	return plans[0].Code
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	b := []byte(s)
	if b[0] >= 'A' && b[0] <= 'Z' {
		b[0] += 'a' - 'A'
	}
	return string(b)
}
