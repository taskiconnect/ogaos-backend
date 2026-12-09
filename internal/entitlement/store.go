package entitlement

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The catalogue changes rarely (an admin edits a package), so it is cached in
// memory for a short time instead of being read on every request. An edit on
// this instance invalidates the cache at once; other instances pick it up
// within catalogTTL. Business-specific data (subscription status, grants,
// suspensions) is never cached, so expiry and suspension take effect on the
// very next request.
const catalogTTL = 60 * time.Second

var (
	catMu      sync.RWMutex
	catCached  *Catalog
	catExpires time.Time
)

// InvalidateCatalog drops the cached catalogue (call after admin edits).
func InvalidateCatalog() {
	catMu.Lock()
	catCached = nil
	catMu.Unlock()
}

type featureRow struct {
	Key               string
	Name              string
	Description       string
	Category          string
	Kind              string
	Status            string
	AddonMonthlyPrice *int64
	SortOrder         int
}

type planRow struct {
	Code         string
	Name         string
	Description  string
	MonthlyPrice int64
	IsPublic     bool
	IsCustom     bool
	GraceDays    int
	SortOrder    int
}

type planEntRow struct {
	PlanCode   string
	FeatureKey string
	LimitValue *int
}

// LoadCatalog returns the catalogue, from cache when fresh.
func LoadCatalog(ctx context.Context, db *gorm.DB) (Catalog, error) {
	catMu.RLock()
	if catCached != nil && time.Now().Before(catExpires) {
		c := *catCached
		catMu.RUnlock()
		return c, nil
	}
	catMu.RUnlock()

	c, err := readCatalog(db.WithContext(ctx))
	if err != nil {
		return Catalog{}, err
	}
	catMu.Lock()
	catCached, catExpires = &c, time.Now().Add(catalogTTL)
	catMu.Unlock()
	return c, nil
}

func readCatalog(db *gorm.DB) (Catalog, error) {
	var fs []featureRow
	if err := db.Table("features").Order("sort_order, key").Find(&fs).Error; err != nil {
		return Catalog{}, err
	}
	var ps []planRow
	if err := db.Table("plans").Order("sort_order, code").Find(&ps).Error; err != nil {
		return Catalog{}, err
	}
	var pe []planEntRow
	if err := db.Table("plan_entitlements").Find(&pe).Error; err != nil {
		return Catalog{}, err
	}
	c := Catalog{Features: make(map[string]Feature, len(fs)), Plans: make(map[string]Plan, len(ps))}
	for _, f := range fs {
		c.Features[f.Key] = Feature(f)
	}
	for _, p := range ps {
		c.Plans[p.Code] = Plan{
			Code: p.Code, Name: p.Name, Description: p.Description, MonthlyPrice: p.MonthlyPrice,
			IsPublic: p.IsPublic, IsCustom: p.IsCustom, GraceDays: p.GraceDays, SortOrder: p.SortOrder,
			Includes: map[string]*int{},
		}
	}
	for _, r := range pe {
		if p, ok := c.Plans[r.PlanCode]; ok {
			p.Includes[r.FeatureKey] = r.LimitValue
		}
	}
	return c, nil
}

type subRow struct {
	Plan               string
	Status             string
	CurrentPeriodEnd   *time.Time
	GracePeriodEndsAt  *time.Time
	CustomMonthlyPrice *int64
}

// LoadSubscription reads the business's subscription and per-business rows.
// A business without a subscription row is on Free.
func LoadSubscription(ctx context.Context, db *gorm.DB, businessID uuid.UUID) (Subscription, []Override, error) {
	db = db.WithContext(ctx)
	var s subRow
	err := db.Table("subscriptions").
		Select("plan, status, current_period_end, grace_period_ends_at, custom_monthly_price").
		Where("business_id = ?", businessID).Take(&s).Error
	sub := Subscription{Plan: FreePlan, Status: "active"}
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
	case err != nil:
		return Subscription{}, nil, err
	default:
		sub = Subscription(s)
	}

	var ov []Override
	if err := db.Table("business_entitlements").
		Select("feature_key, enabled, suspended, limit_value, monthly_price, note").
		Where("business_id = ?", businessID).
		Order("feature_key").
		Find(&ov).Error; err != nil {
		return Subscription{}, nil, err
	}
	return sub, ov, nil
}

// For resolves the entitlements of one business now.
func For(ctx context.Context, db *gorm.DB, businessID uuid.UUID) (*Entitlements, error) {
	cat, err := LoadCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	sub, ov, err := LoadSubscription(ctx, db, businessID)
	if err != nil {
		return nil, err
	}
	return Resolve(cat, sub, ov, time.Now().UTC()), nil
}

// ForMany resolves entitlements for several businesses with two queries in
// total (used by public listings, which must not query once per row).
func ForMany(ctx context.Context, db *gorm.DB, businessIDs []uuid.UUID) (map[uuid.UUID]*Entitlements, error) {
	out := make(map[uuid.UUID]*Entitlements, len(businessIDs))
	if len(businessIDs) == 0 {
		return out, nil
	}
	cat, err := LoadCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	db = db.WithContext(ctx)

	var subs []struct {
		BusinessID uuid.UUID
		subRow
	}
	if err := db.Table("subscriptions").
		Select("business_id, plan, status, current_period_end, grace_period_ends_at, custom_monthly_price").
		Where("business_id IN ?", businessIDs).Find(&subs).Error; err != nil {
		return nil, err
	}
	var ovs []struct {
		BusinessID uuid.UUID
		Override
	}
	if err := db.Table("business_entitlements").
		Select("business_id, feature_key, enabled, suspended, limit_value, monthly_price, note").
		Where("business_id IN ?", businessIDs).Find(&ovs).Error; err != nil {
		return nil, err
	}

	subOf := make(map[uuid.UUID]Subscription, len(subs))
	for _, s := range subs {
		subOf[s.BusinessID] = Subscription(s.subRow)
	}
	ovOf := make(map[uuid.UUID][]Override)
	for _, o := range ovs {
		ovOf[o.BusinessID] = append(ovOf[o.BusinessID], o.Override)
	}
	now := time.Now().UTC()
	for _, id := range businessIDs {
		sub, ok := subOf[id]
		if !ok {
			sub = Subscription{Plan: FreePlan, Status: "active"}
		}
		out[id] = Resolve(cat, sub, ovOf[id], now)
	}
	return out, nil
}
