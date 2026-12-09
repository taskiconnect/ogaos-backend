package platform

import (
	"strings"
	"testing"
	"time"

	"ogaos-backend/internal/pkg/email"
)

func TestNaira(t *testing.T) {
	for kobo, want := range map[int64]string{450000: "₦4,500", 65000000: "₦650,000", 10050: "₦100.50", 0: "₦0"} {
		if got := naira(kobo); got != want {
			t.Errorf("naira(%d) = %q, want %q", kobo, got, want)
		}
	}
}

func TestForPersonFillsPlaceholders(t *testing.T) {
	end := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	p := profile{FirstName: "Chinedu", BusinessName: "Real Time Corporate Services Limited", PlanName: "Pro", PlanPrice: 450000, PeriodEnd: &end}
	c := content{
		Label:       "Subscription ended",
		Subject:     "Your {{plan}} plan has ended",
		Document:    Document{{Kind: "paragraph", Runs: []Run{{Text: "Hi {{first_name}}, {{business_name}} ended on {{period_end}} at {{ plan_price }}."}}}},
		ButtonLabel: "Renew {{plan}}",
		ButtonURL:   "/dashboard/subscription",
		Sender:      "support",
	}
	one := c.forPerson(p)
	if one.Subject != "Your Pro plan has ended" || one.ButtonLabel != "Renew Pro" {
		t.Fatalf("subject/button not filled: %+v", one)
	}
	text := one.Document[0].Runs[0].Text
	if text != "Hi Chinedu, Real Time Corporate Services Limited ended on 6 December 2026 at ₦4,500." {
		t.Fatalf("document not filled: %q", text)
	}
	if !strings.HasSuffix(one.ButtonURL, "/dashboard/subscription") || !strings.HasPrefix(one.ButtonURL, "https://") {
		t.Fatalf("button link: %q", one.ButtonURL)
	}
	body, err := one.emailBody()
	if err != nil || !strings.Contains(body, "SUBSCRIPTION ENDED") && !strings.Contains(body, "Subscription ended") {
		t.Fatalf("body: %v %q", err, body)
	}
	full := email.Layout(one.Subject, body, email.Support)
	for _, want := range []string{"OgaOS", "Renew Pro", "Reply to this email", "max-width:620px", "/support"} {
		if !strings.Contains(full, want) {
			t.Errorf("layout missing %q", want)
		}
	}
}

func TestFallbacksWhenDetailsMissing(t *testing.T) {
	v := profile{}.values()
	if v["first_name"] != "there" || v["business_name"] != "your business" || v["plan_price"] != "free" {
		t.Fatalf("fallbacks: %v", v)
	}
}

func TestContentChecks(t *testing.T) {
	doc := Document{{Kind: "paragraph", Runs: []Run{{Text: "Hello"}}}}
	bad := []content{
		{Subject: "", Document: doc},
		{Subject: "Hi", Document: doc, ButtonLabel: "Go"},
		{Subject: "Hi", Document: doc, ButtonLabel: "Go", ButtonURL: "http://insecure.example"},
		{Subject: "Hi", Document: doc, ButtonLabel: "Go", ButtonURL: "//evil.example"},
		{Subject: "Hi", Document: doc, Sender: "marketing"},
	}
	for i, c := range bad {
		if err := c.check(); err == nil {
			t.Errorf("case %d should fail", i)
		}
	}
	good := content{Subject: "Hi", Document: doc, ButtonLabel: "Go", ButtonURL: "https://ogaos.com/x"}
	if err := good.check(); err != nil || good.Sender != "support" {
		t.Fatalf("good content: %v sender %q", err, good.Sender)
	}
}

func TestAudiences(t *testing.T) {
	for _, a := range []string{"selected", "all", "owners", "expiring", "grace", "expired", "free", "plan:pro"} {
		if !validAudience(a) {
			t.Errorf("%s should be valid", a)
		}
	}
	for _, a := range []string{"", "plan:", "plan:pro'; drop", "everyone"} {
		if validAudience(a) {
			t.Errorf("%q should be invalid", a)
		}
	}
}

func TestSenderForKey(t *testing.T) {
	cases := map[string]email.Sender{"subscription:x": email.Support, "message:1:2": email.Support, "receipt:1": email.NoReply, "invoice:1": email.NoReply, "feebill:1": email.NoReply}
	for k, want := range cases {
		if got := email.SenderForKey(k); got != want {
			t.Errorf("%s: got %s want %s", k, got, want)
		}
	}
}
