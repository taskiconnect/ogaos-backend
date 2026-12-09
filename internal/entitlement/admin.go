package entitlement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ogaos-backend/internal/pkg/usererr"
)

// Admin holds the operations behind the admin package and custom-subscription
// screens. Every change runs in a transaction, locks the business row where a
// business is involved, and writes an audit entry in the same transaction.
type Admin struct{ db *gorm.DB }

func NewAdmin(db *gorm.DB) *Admin { return &Admin{db: db} }

// Actor identifies who made a change for the audit log.
type Actor struct {
	Type string // admin, system, business
	ID   *uuid.UUID
}

func AdminActor(id uuid.UUID) Actor { return Actor{Type: "admin", ID: &id} }

var SystemActor = Actor{Type: "system"}

// Audit appends to subscription_audit_log using tx.
func Audit(tx *gorm.DB, actor Actor, businessID *uuid.UUID, planCode, action, reason string, before, after any) error {
	enc := func(v any) any {
		if v == nil {
			return nil
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return string(b)
	}
	return tx.Exec(`INSERT INTO subscription_audit_log
		(business_id, plan_code, actor_type, actor_id, action, reason, before, after)
		VALUES (?, NULLIF(?, ''), ?, ?, ?, ?, ?::jsonb, ?::jsonb)`,
		businessID, planCode, actor.Type, actor.ID, action, reason, enc(before), enc(after)).Error
}

func requireReason(reason string) error {
	if len(strings.TrimSpace(reason)) < 3 {
		return usererr.Field("reason", "Give a short reason for this change. It is kept in the change history.", nil)
	}
	return nil
}

// ── Catalogue ────────────────────────────────────────────────────────────────

// CatalogView is the catalogue as ordered lists for the admin screen.
type CatalogView struct {
	Features []Feature `json:"features"`
	Plans    []Plan    `json:"plans"`
}

func (a *Admin) Catalog(ctx context.Context) (CatalogView, error) {
	InvalidateCatalog() // admins always see the latest
	cat, err := LoadCatalog(ctx, a.db)
	if err != nil {
		return CatalogView{}, err
	}
	return ViewOf(cat), nil
}

// ViewOf orders a catalogue for display.
func ViewOf(cat Catalog) CatalogView {
	v := CatalogView{}
	for _, f := range cat.Features {
		v.Features = append(v.Features, f)
	}
	for _, p := range cat.Plans {
		v.Plans = append(v.Plans, p)
	}
	sort.Slice(v.Features, func(i, j int) bool {
		if v.Features[i].SortOrder != v.Features[j].SortOrder {
			return v.Features[i].SortOrder < v.Features[j].SortOrder
		}
		return v.Features[i].Key < v.Features[j].Key
	})
	sort.Slice(v.Plans, func(i, j int) bool { return v.Plans[i].SortOrder < v.Plans[j].SortOrder })
	return v
}

type FeaturePatch struct {
	Name              *string `json:"name"`
	Description       *string `json:"description"`
	Status            *string `json:"status"`
	AddonMonthlyPrice *int64  `json:"addon_monthly_price"` // kobo; -1 clears it
	Reason            string  `json:"reason"`
}

func (a *Admin) UpdateFeature(ctx context.Context, actor Actor, key string, p FeaturePatch) (*Feature, error) {
	if err := requireReason(p.Reason); err != nil {
		return nil, err
	}
	updates := map[string]any{"updated_at": time.Now()}
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		if n == "" || len(n) > 120 {
			return nil, usererr.Field("name", "Name must be between 1 and 120 characters.", nil)
		}
		updates["name"] = n
	}
	if p.Description != nil {
		updates["description"] = strings.TrimSpace(*p.Description)
	}
	if p.Status != nil {
		switch *p.Status {
		case StatusAvailable, StatusComingSoon, StatusRetired:
			updates["status"] = *p.Status
		default:
			return nil, usererr.Field("status", "Choose available, coming soon or retired.", nil)
		}
	}
	if p.AddonMonthlyPrice != nil {
		switch {
		case *p.AddonMonthlyPrice == -1:
			updates["addon_monthly_price"] = nil
		case *p.AddonMonthlyPrice < 0:
			return nil, usererr.Field("addon_monthly_price", "Price cannot be negative.", nil)
		default:
			updates["addon_monthly_price"] = *p.AddonMonthlyPrice
		}
	}
	var out featureRow
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var before featureRow
		if err := tx.Table("features").Clauses(clause.Locking{Strength: "UPDATE"}).Where("key = ?", key).Take(&before).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return usererr.WithMessage(usererr.CodeNotFound, "We could not find this feature.", err)
			}
			return err
		}
		if err := tx.Table("features").Where("key = ?", key).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Table("features").Where("key = ?", key).Take(&out).Error; err != nil {
			return err
		}
		return Audit(tx, actor, nil, "", "feature_updated:"+key, p.Reason, before, out)
	})
	if err != nil {
		return nil, err
	}
	InvalidateCatalog()
	f := Feature(out)
	return &f, nil
}

type PlanPatch struct {
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	MonthlyPrice *int64  `json:"monthly_price"` // kobo
	IsPublic     *bool   `json:"is_public"`
	GraceDays    *int    `json:"grace_days"`
	Reason       string  `json:"reason"`
}

// UpdatePlan changes a package's name, price, visibility or grace period.
// A price change applies to new purchases and renewals; periods already paid
// for are not affected.
func (a *Admin) UpdatePlan(ctx context.Context, actor Actor, code string, p PlanPatch) error {
	if err := requireReason(p.Reason); err != nil {
		return err
	}
	updates := map[string]any{"updated_at": time.Now()}
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		if n == "" || len(n) > 60 {
			return usererr.Field("name", "Name must be between 1 and 60 characters.", nil)
		}
		updates["name"] = n
	}
	if p.Description != nil {
		updates["description"] = strings.TrimSpace(*p.Description)
	}
	if p.MonthlyPrice != nil {
		if *p.MonthlyPrice < 0 {
			return usererr.Field("monthly_price", "Price cannot be negative.", nil)
		}
		updates["monthly_price"] = *p.MonthlyPrice
	}
	if p.IsPublic != nil {
		updates["is_public"] = *p.IsPublic
	}
	if p.GraceDays != nil {
		if *p.GraceDays < 0 || *p.GraceDays > 30 {
			return usererr.Field("grace_days", "Grace period must be between 0 and 30 days.", nil)
		}
		updates["grace_days"] = *p.GraceDays
	}
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var before planRow
		if err := tx.Table("plans").Clauses(clause.Locking{Strength: "UPDATE"}).Where("code = ?", code).Take(&before).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return usererr.WithMessage(usererr.CodeNotFound, "We could not find this package.", err)
			}
			return err
		}
		if before.Code == FreePlan && p.MonthlyPrice != nil && *p.MonthlyPrice != 0 {
			return usererr.Field("monthly_price", "The Free package cannot have a price.", nil)
		}
		if before.IsCustom && p.IsPublic != nil && *p.IsPublic {
			return usererr.Field("is_public", "Custom packages are set up per business and cannot be offered at checkout.", nil)
		}
		if err := tx.Table("plans").Where("code = ?", code).Updates(updates).Error; err != nil {
			return err
		}
		var after planRow
		if err := tx.Table("plans").Where("code = ?", code).Take(&after).Error; err != nil {
			return err
		}
		return Audit(tx, actor, nil, code, "plan_updated", p.Reason, before, after)
	})
	if err == nil {
		InvalidateCatalog()
	}
	return err
}

// PlanItem is one feature or limit in a package.
type PlanItem struct {
	FeatureKey string `json:"feature_key"`
	LimitValue *int   `json:"limit_value"`
}

// SetPlanEntitlements replaces what a standard package includes. It applies
// to every business on that package immediately; give individual businesses
// grants if they must keep something being removed.
func (a *Admin) SetPlanEntitlements(ctx context.Context, actor Actor, code string, items []PlanItem, reason string) error {
	if err := requireReason(reason); err != nil {
		return err
	}
	cat, err := readCatalog(a.db.WithContext(ctx))
	if err != nil {
		return err
	}
	plan, ok := cat.Plans[code]
	if !ok {
		return usererr.WithMessage(usererr.CodeNotFound, "We could not find this package.", nil)
	}
	if plan.IsCustom {
		return usererr.WithMessage(usererr.CodeConflict, "Custom packages are configured for each business, not here.", nil)
	}
	if err := validateItems(cat, items); err != nil {
		return err
	}
	err = a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT code FROM plans WHERE code = ? FOR UPDATE", code).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM plan_entitlements WHERE plan_code = ?", code).Error; err != nil {
			return err
		}
		for _, it := range items {
			if err := tx.Exec("INSERT INTO plan_entitlements (plan_code, feature_key, limit_value) VALUES (?, ?, ?)",
				code, it.FeatureKey, it.LimitValue).Error; err != nil {
				return err
			}
		}
		return Audit(tx, actor, nil, code, "plan_entitlements_replaced", reason, plan.Includes, items)
	})
	if err == nil {
		InvalidateCatalog()
	}
	return err
}

func validateItems(cat Catalog, items []PlanItem) error {
	seen := map[string]bool{}
	for _, it := range items {
		f, ok := cat.Features[it.FeatureKey]
		if !ok {
			return usererr.WithMessage(usererr.CodeValidationFailed, "One of the selected features does not exist. Please refresh and try again.", nil)
		}
		if seen[it.FeatureKey] {
			return usererr.WithMessage(usererr.CodeValidationFailed, fmt.Sprintf("%s is selected twice.", f.Name), nil)
		}
		seen[it.FeatureKey] = true
		if f.Status == StatusRetired {
			return usererr.WithMessage(usererr.CodeValidationFailed, fmt.Sprintf("%s has been retired and cannot be added.", f.Name), nil)
		}
		if f.Kind == KindFeature && it.LimitValue != nil {
			return usererr.WithMessage(usererr.CodeValidationFailed, fmt.Sprintf("%s is a feature, not a limit, so it cannot have a number.", f.Name), nil)
		}
		if f.Kind == KindLimit && it.LimitValue != nil && *it.LimitValue < -1 {
			return usererr.WithMessage(usererr.CodeValidationFailed, fmt.Sprintf("%s must be a number of 0 or more, or unlimited.", f.Name), nil)
		}
	}
	return nil
}

// ── Businesses ───────────────────────────────────────────────────────────────

// BusinessView is everything the admin needs to manage one business's package.
type BusinessView struct {
	BusinessID          uuid.UUID     `json:"business_id"`
	Plan                string        `json:"plan"`
	PlanName            string        `json:"plan_name"`
	Status              string        `json:"status"`
	CurrentPeriodStart  *time.Time    `json:"current_period_start"`
	CurrentPeriodEnd    *time.Time    `json:"current_period_end"`
	BillingPeriodMonths int           `json:"billing_period_months"`
	CustomMonthlyPrice  *int64        `json:"custom_monthly_price"`
	MonthlyPrice        int64         `json:"monthly_price"`
	ComputedFeatureSum  int64         `json:"computed_feature_sum"`
	PeriodTotal         int64         `json:"period_total"`
	Entitlements        *Entitlements `json:"entitlements"`
	Overrides           []Override    `json:"overrides"`
}

func (a *Admin) Business(ctx context.Context, businessID uuid.UUID) (*BusinessView, error) {
	db := a.db.WithContext(ctx)
	var exists int64
	if err := db.Table("businesses").Where("id = ?", businessID).Count(&exists).Error; err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, usererr.WithMessage(usererr.CodeNotFound, "We could not find this business.", nil)
	}
	cat, err := LoadCatalog(ctx, a.db)
	if err != nil {
		return nil, err
	}
	sub, ov, err := LoadSubscription(ctx, a.db, businessID)
	if err != nil {
		return nil, err
	}
	var extra struct {
		CurrentPeriodStart  *time.Time
		BillingPeriodMonths int
	}
	_ = db.Table("subscriptions").Select("current_period_start, billing_period_months").Where("business_id = ?", businessID).Take(&extra).Error
	if extra.BillingPeriodMonths == 0 {
		extra.BillingPeriodMonths = 1
	}
	price := MonthlyPrice(cat, sub, ov)
	if ov == nil {
		ov = []Override{}
	}
	return &BusinessView{
		BusinessID: businessID, Plan: sub.Plan, PlanName: cat.Plans[sub.Plan].Name, Status: sub.Status,
		CurrentPeriodStart: extra.CurrentPeriodStart, CurrentPeriodEnd: sub.CurrentPeriodEnd,
		BillingPeriodMonths: extra.BillingPeriodMonths, CustomMonthlyPrice: sub.CustomMonthlyPrice,
		MonthlyPrice: price, ComputedFeatureSum: SumFeaturePrices(cat, ov),
		PeriodTotal:  price * int64(extra.BillingPeriodMonths),
		Entitlements: Resolve(cat, sub, ov, time.Now().UTC()), Overrides: ov,
	}, nil
}

// CustomItem is one feature or limit in a Custom package.
type CustomItem struct {
	FeatureKey   string `json:"feature_key"`
	LimitValue   *int   `json:"limit_value"`
	MonthlyPrice *int64 `json:"monthly_price"` // kobo; nil uses the catalogue add-on price
}

type CustomRequest struct {
	Items        []CustomItem `json:"items"`
	MonthlyPrice *int64       `json:"monthly_price"` // agreed total per month (kobo); nil = sum of items
	PeriodMonths int          `json:"period_months"`
	ActivateNow  bool         `json:"activate_now"` // true when paid offline or given free; false = business pays at checkout
	Reason       string       `json:"reason"`
}

// ConfigureCustom creates or changes a business's Custom package.
//
// With ActivateNow the package starts immediately for PeriodMonths (for an
// offline payment or an agreed free period). Without it, the configuration is
// saved and the business pays the agreed price through normal checkout; a
// currently running period keeps its end date.
func (a *Admin) ConfigureCustom(ctx context.Context, actor Actor, businessID uuid.UUID, req CustomRequest) (*BusinessView, error) {
	if err := requireReason(req.Reason); err != nil {
		return nil, err
	}
	if req.PeriodMonths < 1 || req.PeriodMonths > 24 {
		return nil, usererr.Field("period_months", "Billing period must be between 1 and 24 months.", nil)
	}
	if req.MonthlyPrice != nil && *req.MonthlyPrice < 0 {
		return nil, usererr.Field("monthly_price", "Price cannot be negative.", nil)
	}
	cat, err := readCatalog(a.db.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	items := make([]PlanItem, 0, len(req.Items))
	hasFeature := false
	for _, it := range req.Items {
		items = append(items, PlanItem{FeatureKey: it.FeatureKey, LimitValue: it.LimitValue})
		if it.MonthlyPrice != nil && *it.MonthlyPrice < 0 {
			return nil, usererr.Field("items", "Feature prices cannot be negative.", nil)
		}
		if f, ok := cat.Features[it.FeatureKey]; ok && f.Kind == KindFeature {
			hasFeature = true
		}
	}
	if err := validateItems(cat, items); err != nil {
		return nil, err
	}
	if !hasFeature {
		return nil, usererr.Field("items", "Choose at least one feature for this package.", nil)
	}

	err = a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT id FROM businesses WHERE id = ? FOR UPDATE", businessID).Error; err != nil {
			return err
		}
		var found int64
		if err := tx.Table("businesses").Where("id = ?", businessID).Count(&found).Error; err != nil {
			return err
		}
		if found == 0 {
			return usererr.WithMessage(usererr.CodeNotFound, "We could not find this business.", nil)
		}
		beforeSub, beforeOv, err := LoadSubscription(ctx, tx, businessID)
		if err != nil {
			return err
		}

		// Replace the grants; keep suspensions of features not being granted.
		if err := tx.Exec("DELETE FROM business_entitlements WHERE business_id = ? AND enabled AND NOT suspended", businessID).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE business_entitlements SET enabled = false, limit_value = NULL, monthly_price = NULL WHERE business_id = ? AND suspended", businessID).Error; err != nil {
			return err
		}
		for _, it := range req.Items {
			if err := tx.Exec(`INSERT INTO business_entitlements
				(business_id, feature_key, enabled, suspended, limit_value, monthly_price, note, updated_by)
				VALUES (?, ?, true, false, ?, ?, ?, ?)
				ON CONFLICT (business_id, feature_key) DO UPDATE SET
				  enabled = true, suspended = false, limit_value = EXCLUDED.limit_value,
				  monthly_price = EXCLUDED.monthly_price, note = EXCLUDED.note,
				  updated_by = EXCLUDED.updated_by, updated_at = now()`,
				businessID, it.FeatureKey, it.LimitValue, it.MonthlyPrice, "Custom package", actor.ID).Error; err != nil {
				return err
			}
		}

		now := time.Now().UTC()
		set := map[string]any{
			"plan": CustomPlan, "custom_monthly_price": req.MonthlyPrice,
			"billing_period_months": req.PeriodMonths, "updated_at": now,
		}
		if req.ActivateNow {
			end := now.AddDate(0, req.PeriodMonths, 0)
			set["status"], set["current_period_start"], set["current_period_end"] = "active", now, end
			set["grace_period_ends_at"] = nil
		}
		res := tx.Table("subscriptions").Where("business_id = ?", businessID).Updates(set)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			status := "expired" // nothing usable until paid or activated
			var start, end *time.Time
			if req.ActivateNow {
				s, e := now, now.AddDate(0, req.PeriodMonths, 0)
				status, start, end = "active", &s, &e
			}
			if err := tx.Exec(`INSERT INTO subscriptions
				(business_id, plan, status, current_period_start, current_period_end, custom_monthly_price, billing_period_months)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				businessID, CustomPlan, status, start, end, req.MonthlyPrice, req.PeriodMonths).Error; err != nil {
				return err
			}
		}
		action := "custom_configured"
		if req.ActivateNow {
			action = "custom_activated"
		}
		return Audit(tx, actor, &businessID, CustomPlan, action, req.Reason,
			map[string]any{"plan": beforeSub.Plan, "status": beforeSub.Status, "custom_monthly_price": beforeSub.CustomMonthlyPrice, "entitlements": beforeOv},
			req)
	})
	if err != nil {
		return nil, err
	}
	return a.Business(ctx, businessID)
}

// SetFeatureState suspends or reactivates one feature for one business.
func (a *Admin) SetFeatureState(ctx context.Context, actor Actor, businessID uuid.UUID, key string, suspend bool, reason string) (*BusinessView, error) {
	if err := requireReason(reason); err != nil {
		return nil, err
	}
	cat, err := LoadCatalog(ctx, a.db)
	if err != nil {
		return nil, err
	}
	if f, ok := cat.Features[key]; !ok || f.Kind != KindFeature {
		return nil, usererr.WithMessage(usererr.CodeNotFound, "We could not find this feature.", nil)
	}
	err = a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT id FROM businesses WHERE id = ? FOR UPDATE", businessID).Error; err != nil {
			return err
		}
		if suspend {
			if err := tx.Exec(`INSERT INTO business_entitlements (business_id, feature_key, enabled, suspended, note, updated_by)
				VALUES (?, ?, false, true, ?, ?)
				ON CONFLICT (business_id, feature_key) DO UPDATE SET suspended = true, note = EXCLUDED.note,
				  updated_by = EXCLUDED.updated_by, updated_at = now()`,
				businessID, key, "Suspended: "+reason, actor.ID).Error; err != nil {
				return err
			}
		} else {
			// Lift the suspension: a pure suspension row is removed; a suspended
			// grant becomes an active grant again.
			if err := tx.Exec(`DELETE FROM business_entitlements
				WHERE business_id = ? AND feature_key = ? AND NOT enabled`, businessID, key).Error; err != nil {
				return err
			}
			if err := tx.Exec(`UPDATE business_entitlements SET suspended = false, updated_by = ?, updated_at = now()
				WHERE business_id = ? AND feature_key = ? AND enabled`, actor.ID, businessID, key).Error; err != nil {
				return err
			}
		}
		action := "feature_reactivated:" + key
		if suspend {
			action = "feature_suspended:" + key
		}
		return Audit(tx, actor, &businessID, "", action, reason, nil, map[string]any{"feature": key, "suspended": suspend})
	})
	if err != nil {
		return nil, err
	}
	return a.Business(ctx, businessID)
}

// AuditEntry is one row of the change history.
type AuditEntry struct {
	ID        uuid.UUID       `json:"id"`
	PlanCode  *string         `json:"plan_code"`
	ActorType string          `json:"actor_type"`
	ActorID   *uuid.UUID      `json:"actor_id"`
	ActorName *string         `json:"actor_name"`
	Action    string          `json:"action"`
	Reason    string          `json:"reason"`
	Before    json.RawMessage `json:"before"`
	After     json.RawMessage `json:"after"`
	CreatedAt time.Time       `json:"created_at"`
}

// History returns the most recent changes for a business (or, with a nil
// business, for package configuration).
func (a *Admin) History(ctx context.Context, businessID *uuid.UUID, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q := a.db.WithContext(ctx).Table("subscription_audit_log l").
		Select(`l.id, l.plan_code, l.actor_type, l.actor_id,
		        NULLIF(trim(coalesce(pa.first_name,'') || ' ' || coalesce(pa.last_name,'')), '') AS actor_name,
		        l.action, l.reason, coalesce(l.before::text, 'null') AS before,
		        coalesce(l.after::text, 'null') AS after, l.created_at`).
		Joins("LEFT JOIN platform_admins pa ON pa.id = l.actor_id AND l.actor_type = 'admin'").
		Order("l.created_at DESC").Limit(limit)
	if businessID != nil {
		q = q.Where("l.business_id = ?", *businessID)
	} else {
		q = q.Where("l.business_id IS NULL")
	}
	var rows []struct {
		ID        uuid.UUID
		PlanCode  *string
		ActorType string
		ActorID   *uuid.UUID
		ActorName *string
		Action    string
		Reason    string
		Before    string
		After     string
		CreatedAt time.Time
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]AuditEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, AuditEntry{
			ID: r.ID, PlanCode: r.PlanCode, ActorType: r.ActorType, ActorID: r.ActorID, ActorName: r.ActorName,
			Action: r.Action, Reason: r.Reason, Before: json.RawMessage(r.Before), After: json.RawMessage(r.After),
			CreatedAt: r.CreatedAt,
		})
	}
	return out, nil
}
