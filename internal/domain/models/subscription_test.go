package models

import (
	"testing"
	"time"
)

func TestEntitlementDates(t *testing.T) {
	now := time.Now().UTC()
	past := now.Add(-time.Second)
	future := now.Add(time.Hour)
	cases := []struct {
		sub  Subscription
		want bool
	}{{Subscription{Plan: "free", Status: "active"}, true}, {Subscription{Plan: "growth", Status: "active"}, false}, {Subscription{Plan: "growth", Status: "active", CurrentPeriodEnd: &past}, false}, {Subscription{Plan: "growth", Status: "active", CurrentPeriodEnd: &future}, true}, {Subscription{Plan: "pro", Status: "grace_period", GracePeriodEndsAt: &future}, true}, {Subscription{Plan: "pro", Status: "grace_period", GracePeriodEndsAt: &past}, false}}
	for _, c := range cases {
		if got := c.sub.ActiveAt(now); got != c.want {
			t.Fatalf("%+v got %v want %v", c.sub, got, c.want)
		}
	}
}
