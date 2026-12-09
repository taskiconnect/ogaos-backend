package ticketrules

import (
	"strings"
	"testing"
	"time"
)

func TestPaystackFee(t *testing.T) {
	cases := map[int64]int64{
		200000:   3000,   // ₦2,000 → 1.5% = ₦30, no flat fee under ₦2,500
		250000:   13750,  // ₦2,500 → ₦37.50 + ₦100
		500000:   17500,  // ₦5,000 → ₦75 + ₦100
		20000000: 200000, // ₦200,000 → capped at ₦2,000
	}
	for amount, want := range cases {
		if got := PaystackFee(amount); got != want {
			t.Errorf("fee(%d) = %d, want %d", amount, got, want)
		}
	}
}

func TestPriceAbsorbed(t *testing.T) {
	// 2 × ₦5,000: buyer pays ₦10,000; ₦100 OgaOS + ₦250 Paystack come out of it.
	got := Price([]Line{{UnitPrice: 500000, Quantity: 2}}, FeesAbsorbed)
	if got.Total != 1000000 || got.BuyerFees != 0 || got.ServiceCharge != 10000 || got.ProcessingFee != 25000 || got.BusinessGets != 965000 {
		t.Fatalf("%+v", got)
	}
}

func TestPricePassedOnGivesBusinessFullPrice(t *testing.T) {
	for _, price := range []int64{50000, 200000, 240000, 500000, 2000000, 15000000} {
		got := Price([]Line{{UnitPrice: price, Quantity: 1}}, FeesPassedOn)
		if got.BusinessGets < price || got.BusinessGets > price+1 {
			t.Errorf("price %d: business gets %d (%+v)", price, got.BusinessGets, got)
		}
		if got.Total != got.Subtotal+got.BuyerFees || got.ProcessingFee != PaystackFee(got.Total) {
			t.Errorf("price %d: inconsistent %+v", price, got)
		}
	}
}

func TestFreeOrdersHaveNoFees(t *testing.T) {
	for _, mode := range []string{FeesAbsorbed, FeesPassedOn} {
		if got := Price([]Line{{UnitPrice: 0, Quantity: 3}}, mode); got.Total != 0 || got.ServiceCharge != 0 || got.BuyerFees != 0 {
			t.Fatalf("%s: free order charged: %+v", mode, got)
		}
	}
}

func TestCheckQuantities(t *testing.T) {
	if CheckQuantities([]int{0, 0}, 10) == nil {
		t.Error("empty order accepted")
	}
	if CheckQuantities([]int{6, 5}, 10) == nil {
		t.Error("over the limit accepted")
	}
	if CheckQuantities([]int{-1, 3}, 10) == nil {
		t.Error("negative accepted")
	}
	if err := CheckQuantities([]int{2, 3}, 10); err != nil {
		t.Error(err)
	}
}

func TestCodes(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		c, err := NewTicketCode()
		if err != nil || len(c) != 13 || !strings.HasPrefix(c, "OGA-") || strings.ContainsAny(c[4:], "01OIL") {
			t.Fatalf("bad code %q %v", c, err)
		}
		if seen[c] {
			t.Fatalf("duplicate %s", c)
		}
		seen[c] = true
		if NormaliseCode(strings.ToLower(strings.ReplaceAll(c, "-", " "))) != c {
			t.Fatalf("normalise failed for %s", c)
		}
	}
}

func TestSlug(t *testing.T) {
	s, _ := Slug("  Owambe Night 2026!! ")
	if !strings.HasPrefix(s, "owambe-night-2026-") || len(s) != len("owambe-night-2026-")+4 {
		t.Fatal(s)
	}
	s, _ = Slug("***")
	if !strings.HasPrefix(s, "event-") {
		t.Fatal(s)
	}
}

func TestSalesOpen(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	start := now.Add(48 * time.Hour)
	end := now.Add(-time.Minute)
	cases := []struct {
		status string
		end    *time.Time
		start  time.Time
		open   bool
	}{
		{"published", nil, start, true},
		{"draft", nil, start, false},
		{"cancelled", nil, start, false},
		{"published", &end, start, false},
		{"published", nil, now.Add(-time.Hour), false},
	}
	for i, c := range cases {
		if open, _ := SalesOpen(now, c.status, c.start, c.end); open != c.open {
			t.Errorf("case %d: got %v", i, open)
		}
	}
}
