package entitlement

import (
	"reflect"
	"testing"
	"time"
)

func ip(v int) *int             { return &v }
func i64(v int64) *int64        { return &v }
func tp(t time.Time) *time.Time { return &t }

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// testCatalog mirrors the seed in migration 000025.
func testCatalog() Catalog {
	f := func(key, kind, status string, price *int64) Feature {
		return Feature{Key: key, Kind: kind, Status: status, AddonMonthlyPrice: price}
	}
	features := []Feature{
		f(Dashboard, KindFeature, StatusAvailable, nil),
		f(Sales, KindFeature, StatusAvailable, i64(50000)),
		f(Products, KindFeature, StatusAvailable, i64(50000)),
		f(Invoices, KindFeature, StatusAvailable, i64(70000)),
		f(DebtTracking, KindFeature, StatusAvailable, i64(50000)),
		f(Recruitment, KindFeature, StatusAvailable, nil),
		f(Attendance, KindFeature, StatusComingSoon, nil),
		f("old_thing", KindFeature, StatusRetired, nil),
		f(LimitStaff, KindLimit, StatusAvailable, nil),
		f(LimitSalesPerMonth, KindLimit, StatusAvailable, nil),
	}
	cat := Catalog{Features: map[string]Feature{}, Plans: map[string]Plan{}}
	for _, x := range features {
		cat.Features[x.Key] = x
	}
	cat.Plans[FreePlan] = Plan{Code: FreePlan, Includes: map[string]*int{Dashboard: nil, Sales: nil, LimitStaff: ip(0), LimitSalesPerMonth: ip(5)}}
	cat.Plans["growth"] = Plan{Code: "growth", MonthlyPrice: 185000, Includes: map[string]*int{Dashboard: nil, Sales: nil, Invoices: nil, LimitStaff: ip(5)}}
	cat.Plans["premium"] = Plan{Code: "premium", MonthlyPrice: 650000, Includes: map[string]*int{Dashboard: nil, Sales: nil, Invoices: nil, Recruitment: nil, Attendance: nil, "old_thing": nil, LimitStaff: nil}}
	cat.Plans[CustomPlan] = Plan{Code: CustomPlan, IsCustom: true, Includes: map[string]*int{}}
	return cat
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return sortStrings(out)
}

func sortStrings(s []string) []string {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}

func TestActivePlanGetsItsFeaturesAndLimits(t *testing.T) {
	e := Resolve(testCatalog(), Subscription{Plan: "growth", Status: "active", CurrentPeriodEnd: tp(now.Add(48 * time.Hour))}, nil, now)
	if !e.Active || e.EffectivePlan != "growth" {
		t.Fatalf("%+v", e)
	}
	if !e.Has(Invoices) || e.Has(Recruitment) {
		t.Fatalf("features %v", keys(e.Features))
	}
	if v, ok := e.Limit(LimitStaff); !ok || v != 5 {
		t.Fatalf("staff limit %d %v", v, ok)
	}
	if _, ok := e.Limit(LimitSalesPerMonth); ok {
		t.Fatal("growth has no monthly sales cap")
	}
}

func TestExpiredFallsBackToFree(t *testing.T) {
	e := Resolve(testCatalog(), Subscription{Plan: "growth", Status: "active", CurrentPeriodEnd: tp(now.Add(-time.Hour))}, nil, now)
	if e.Active || e.EffectivePlan != FreePlan || e.Plan != "growth" {
		t.Fatalf("%+v", e)
	}
	if !e.Has(Sales) || e.Has(Invoices) {
		t.Fatalf("expired business should keep free tools only: %v", keys(e.Features))
	}
	if v, _ := e.Limit(LimitSalesPerMonth); v != 5 {
		t.Fatal("free monthly cap applies after expiry")
	}
}

func TestGracePeriodKeepsAccess(t *testing.T) {
	sub := Subscription{Plan: "growth", Status: "grace_period", CurrentPeriodEnd: tp(now.Add(-time.Hour)), GracePeriodEndsAt: tp(now.Add(time.Hour))}
	if e := Resolve(testCatalog(), sub, nil, now); !e.Has(Invoices) {
		t.Fatal("grace period must keep paid features")
	}
	sub.GracePeriodEndsAt = tp(now.Add(-time.Minute))
	if e := Resolve(testCatalog(), sub, nil, now); e.Has(Invoices) {
		t.Fatal("ended grace period must not")
	}
}

func TestComingSoonAndRetiredAreNotUsable(t *testing.T) {
	e := Resolve(testCatalog(), Subscription{Plan: "premium", Status: "active", CurrentPeriodEnd: tp(now.Add(time.Hour))}, nil, now)
	if e.Has(Attendance) || e.Has("old_thing") {
		t.Fatal("unreleased or retired features must not be usable")
	}
	if !reflect.DeepEqual(e.ComingSoon, []string{Attendance}) {
		t.Fatalf("coming soon %v", e.ComingSoon)
	}
	if v, _ := e.Limit(LimitStaff); v != Unlimited {
		t.Fatalf("nil limit in a plan means unlimited, got %d", v)
	}
}

func TestCustomPackageIsOnlyWhatWasGranted(t *testing.T) {
	ov := []Override{
		{FeatureKey: Sales, Enabled: true},
		{FeatureKey: Invoices, Enabled: true, MonthlyPrice: i64(90000)},
		{FeatureKey: DebtTracking, Enabled: true},
		{FeatureKey: LimitStaff, Enabled: true, LimitValue: ip(3)},
	}
	sub := Subscription{Plan: CustomPlan, Status: "active", CurrentPeriodEnd: tp(now.Add(time.Hour))}
	e := Resolve(testCatalog(), sub, ov, now)
	if got := keys(e.Features); !reflect.DeepEqual(got, []string{DebtTracking, Invoices, Sales}) {
		t.Fatalf("custom features %v", got)
	}
	if v, _ := e.Limit(LimitStaff); v != 3 {
		t.Fatalf("custom staff limit %d", v)
	}
	// Price: agreed per-feature price wins, otherwise the catalogue add-on price.
	if p := MonthlyPrice(testCatalog(), sub, ov); p != 50000+90000+50000 {
		t.Fatalf("custom price %d", p)
	}
	agreed := int64(150000)
	sub.CustomMonthlyPrice = &agreed
	if p := MonthlyPrice(testCatalog(), sub, ov); p != agreed {
		t.Fatalf("agreed total should win, got %d", p)
	}
}

func TestExpiredCustomLosesGrants(t *testing.T) {
	ov := []Override{{FeatureKey: Invoices, Enabled: true}}
	e := Resolve(testCatalog(), Subscription{Plan: CustomPlan, Status: "expired"}, ov, now)
	if e.Has(Invoices) || !e.Has(Sales) {
		t.Fatalf("expired custom should be free only: %v", keys(e.Features))
	}
}

func TestSuspensionAlwaysWins(t *testing.T) {
	sub := Subscription{Plan: "growth", Status: "active", CurrentPeriodEnd: tp(now.Add(time.Hour))}
	ov := []Override{{FeatureKey: Invoices, Suspended: true}}
	e := Resolve(testCatalog(), sub, ov, now)
	if e.Has(Invoices) {
		t.Fatal("suspended feature must be off")
	}
	if !reflect.DeepEqual(e.Suspended, []string{Invoices}) {
		t.Fatalf("suspended list %v", e.Suspended)
	}
	// Suspending a free feature also applies after expiry.
	sub.CurrentPeriodEnd = tp(now.Add(-time.Hour))
	e = Resolve(testCatalog(), sub, []Override{{FeatureKey: Sales, Suspended: true}}, now)
	if e.Has(Sales) {
		t.Fatal("suspension must apply on free fallback too")
	}
	// A suspended custom grant is excluded from the computed price.
	csub := Subscription{Plan: CustomPlan, Status: "active", CurrentPeriodEnd: tp(now.Add(time.Hour))}
	if p := MonthlyPrice(testCatalog(), csub, []Override{{FeatureKey: Sales, Enabled: true, Suspended: true}}); p != 0 {
		t.Fatalf("suspended grant priced at %d", p)
	}
}

func TestExtraGrantOnStandardPlan(t *testing.T) {
	sub := Subscription{Plan: "growth", Status: "active", CurrentPeriodEnd: tp(now.Add(time.Hour))}
	e := Resolve(testCatalog(), sub, []Override{{FeatureKey: Recruitment, Enabled: true}, {FeatureKey: LimitStaff, Enabled: true, LimitValue: ip(8)}}, now)
	if !e.Has(Recruitment) {
		t.Fatal("extra grant should apply")
	}
	if v, _ := e.Limit(LimitStaff); v != 8 {
		t.Fatalf("limit override %d", v)
	}
}

func TestNoSubscriptionIsFree(t *testing.T) {
	e := Resolve(testCatalog(), Subscription{}, nil, now)
	if !e.Active || e.EffectivePlan != FreePlan || !e.Has(Sales) {
		t.Fatalf("%+v", e)
	}
}

func TestUnknownFeatureRowsIgnored(t *testing.T) {
	sub := Subscription{Plan: CustomPlan, Status: "active", CurrentPeriodEnd: tp(now.Add(time.Hour))}
	e := Resolve(testCatalog(), sub, []Override{{FeatureKey: "not_in_catalogue", Enabled: true}}, now)
	if e.Has("not_in_catalogue") {
		t.Fatal("only catalogued features can be granted")
	}
}
