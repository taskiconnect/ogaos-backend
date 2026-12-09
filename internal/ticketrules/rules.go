// Package ticketrules holds the plain rules of event ticketing: prices and
// the OgaOS service charge, ticket codes, links and order limits. It has no
// database or network code so it can be tested on its own.
package ticketrules

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
)

// ServiceChargeKobo is the flat OgaOS charge on every paid ticket payment
// (₦100), once per payment. Free orders have no charge.
const ServiceChargeKobo int64 = 100_00

// Paystack's local card/transfer fee: 1.5%, plus ₦100 on payments of ₦2,500
// or more, capped at ₦2,000 per payment.
const (
	PaystackPercentBps   int64 = 150 // 1.5%
	PaystackFlatKobo     int64 = 100_00
	PaystackFlatFromKobo int64 = 2_500_00
	PaystackCapKobo      int64 = 2_000_00
)

// HoldFor is how long tickets are kept for a buyer while they pay.
const HoldFor = 30 * time.Minute

// MinPaidPriceKobo is the lowest price of a paid ticket (₦500), so the
// business always receives something after the fees.
const MinPaidPriceKobo int64 = 500_00

// Who pays the fees, chosen by the business for each event.
const (
	FeesAbsorbed = "absorb"  // buyers pay the ticket price; fees come out of it
	FeesPassedOn = "pass_on" // buyers pay the ticket price plus the fees
)

// ValidFeeMode reports whether m is one of the two choices.
func ValidFeeMode(m string) bool { return m == FeesAbsorbed || m == FeesPassedOn }

// PaystackFee estimates Paystack's fee on a payment of `amount` kobo.
func PaystackFee(amount int64) int64 {
	if amount <= 0 {
		return 0
	}
	fee := (amount*PaystackPercentBps + 9_999) / 10_000 // round up to the kobo
	if amount >= PaystackFlatFromKobo {
		fee += PaystackFlatKobo
	}
	if fee > PaystackCapKobo {
		fee = PaystackCapKobo
	}
	return fee
}

// Line is one ticket type in an order.
type Line struct {
	UnitPrice int64 // kobo
	Quantity  int
}

// Totals of an order. Subtotal is the tickets at the business's prices.
// BuyerFees is what the buyer pays on top (0 when the business absorbs the
// fees). ServiceCharge goes to OgaOS and ProcessingFee (an estimate) to
// Paystack; BusinessGets is what Paystack settles to the business.
type Totals struct {
	FeeMode       string
	Subtotal      int64
	ServiceCharge int64
	ProcessingFee int64
	BuyerFees     int64
	Total         int64
	BusinessGets  int64
}

// Price works out an order for the event's fee choice.
func Price(lines []Line, feeMode string) Totals {
	t := Totals{FeeMode: feeMode}
	for _, l := range lines {
		t.Subtotal += l.UnitPrice * int64(l.Quantity)
	}
	if t.Subtotal == 0 {
		return t // free tickets: no fees at all
	}
	t.ServiceCharge = ServiceChargeKobo
	if feeMode == FeesPassedOn {
		// Gross up so that, after OgaOS's charge and Paystack's fee, the
		// business receives its full ticket price.
		total := t.Subtotal + t.ServiceCharge
		for i := 0; i < 20; i++ {
			next := t.Subtotal + t.ServiceCharge + PaystackFee(total)
			if next == total {
				break
			}
			total = next
		}
		for total-t.ServiceCharge-PaystackFee(total) < t.Subtotal {
			total++
		}
		t.Total = total
		t.BuyerFees = total - t.Subtotal
	} else {
		t.Total = t.Subtotal
	}
	t.ProcessingFee = PaystackFee(t.Total)
	t.BusinessGets = t.Total - t.ServiceCharge - t.ProcessingFee
	return t
}

// CheckQuantities validates an order's quantities against the event's limit.
func CheckQuantities(quantities []int, maxPerOrder int) error {
	total := 0
	for _, q := range quantities {
		if q < 0 {
			return errors.New("quantities cannot be negative")
		}
		total += q
	}
	if total == 0 {
		return errors.New("choose at least one ticket")
	}
	if total > maxPerOrder {
		return fmt.Errorf("you can buy up to %d tickets in one order", maxPerOrder)
	}
	return nil
}

// Code alphabet leaves out 0/O, 1/I/L so codes read clearly at the door.
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

func randomFrom(alphabet string, n int) (string, error) {
	var b strings.Builder
	max := big.NewInt(int64(len(alphabet)))
	for i := 0; i < n; i++ {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(alphabet[v.Int64()])
	}
	return b.String(), nil
}

// NewTicketCode returns a code like OGA-7KQ4-M2XD (about 850 billion
// possibilities, so codes cannot be guessed).
func NewTicketCode() (string, error) {
	s, err := randomFrom(codeAlphabet, 8)
	if err != nil {
		return "", err
	}
	return "OGA-" + s[:4] + "-" + s[4:], nil
}

// NormaliseCode turns what staff typed or scanned into the stored form:
// "oga 7kq4 m2xd" → "OGA-7KQ4-M2XD".
func NormaliseCode(in string) string {
	s := strings.ToUpper(strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, in))
	if len(s) == 11 && strings.HasPrefix(s, "OGA") {
		return "OGA-" + s[3:7] + "-" + s[7:]
	}
	return s
}

// NewReference is the Paystack reference of an order.
func NewReference() (string, error) {
	s, err := randomFrom(codeAlphabet, 16)
	return "TKT_" + s, err
}

// NewAccessToken opens a buyer's tickets; 32 random bytes.
func NewAccessToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug makes an event link from its title plus a short random part, so
// events with the same name never clash: "Owambe Night 2026" →
// "owambe-night-2026-k3fq".
func Slug(title string) (string, error) {
	base := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(base) > 80 {
		base = strings.Trim(base[:80], "-")
	}
	if base == "" {
		base = "event"
	}
	suffix, err := randomFrom("abcdefghjkmnpqrstuvwxyz23456789", 4)
	if err != nil {
		return "", err
	}
	return base + "-" + suffix, nil
}

// SalesOpen reports whether tickets can be bought now.
func SalesOpen(now time.Time, status string, startsAt time.Time, salesEnd *time.Time) (bool, string) {
	switch {
	case status == "cancelled":
		return false, "This event has been cancelled."
	case status != "published":
		return false, "Tickets are not on sale yet."
	case salesEnd != nil && !now.Before(*salesEnd):
		return false, "Ticket sales for this event have closed."
	case !now.Before(startsAt):
		return false, "This event has already started."
	}
	return true, ""
}
