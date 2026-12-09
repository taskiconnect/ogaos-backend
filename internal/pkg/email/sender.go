package email

import (
	"os"
	"strings"
)

// Sender says which OgaOS address an email goes out from.
//
//	NoReply  do-not-reply@ogaos.com  automatic mail nobody needs to answer:
//	                                 codes, sign-in links, receipts, invoices,
//	                                 tickets, downloads, payout notices
//	Support  support@ogaos.com       account and billing matters where the
//	                                 owner may need help: renewals, expired
//	                                 plans, failed payments, admin notices
//	Customer customer@ogaos.com      news for OgaOS customers: welcome,
//	                                 new features, upgrade offers, win-back
//
// Each address can be set with EMAIL_FROM_NOREPLY, EMAIL_FROM_SUPPORT and
// EMAIL_FROM_CUSTOMER (for example "OgaOS <support@ogaos.com>"). When one is
// not set, EMAIL_FROM is used, so nothing changes until the domain is ready.
type Sender string

const (
	NoReply  Sender = "noreply"
	Support  Sender = "support"
	Customer Sender = "customer"
)

func ValidSender(s string) bool {
	switch Sender(s) {
	case NoReply, Support, Customer:
		return true
	}
	return false
}

// From returns the From header for a sender.
func From(s Sender) string {
	env := map[Sender]string{NoReply: "EMAIL_FROM_NOREPLY", Support: "EMAIL_FROM_SUPPORT", Customer: "EMAIL_FROM_CUSTOMER"}[s]
	if env != "" {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	return strings.TrimSpace(os.Getenv("EMAIL_FROM"))
}

// Configured reports whether any sending address is set.
func Configured() bool {
	return From(NoReply) != "" || From(Support) != "" || From(Customer) != ""
}

// SenderForKey picks the sender for outbox rows written before the sender
// column existed, or by code that does not set it.
func SenderForKey(key string) Sender {
	switch {
	case strings.HasPrefix(key, "subscription:"), strings.HasPrefix(key, "message:"):
		return Support
	default:
		return NoReply
	}
}
