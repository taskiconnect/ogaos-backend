package usererr

import (
	"regexp"
	"strings"
)

// Redact removes personal data and secrets from text before it is logged.
// Logs keep enough to diagnose (shape of the value, last digits) without
// storing customer contact details, credentials or payment data.
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = reJWT.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = reBearer.ReplaceAllString(s, "${1}[REDACTED_TOKEN]")
	s = reAPIKey.ReplaceAllString(s, "[REDACTED_KEY]")
	s = reSecretKV.ReplaceAllString(s, "${1}${2}[REDACTED]")
	s = reEmail.ReplaceAllStringFunc(s, maskEmail)
	s = reLongDigits.ReplaceAllStringFunc(s, maskDigits)
	if len(s) > 2000 {
		s = s[:2000] + "…[truncated]"
	}
	return s
}

var (
	reJWT        = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}`)
	reBearer     = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	reAPIKey     = regexp.MustCompile(`\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]+|\bFLWSECK[A-Za-z0-9_-]+|\bprivate_[A-Za-z0-9+/=]{10,}`)
	reSecretKV   = regexp.MustCompile(`(?i)("?(?:password|passwd|pwd|secret|token|otp|pin|cvv|authorization|api_key|apikey|access_token|refresh_token)"?)(\s*[:=]\s*"?)[^\s",}&]+`)
	reEmail      = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	reLongDigits = regexp.MustCompile(`\+?\d{7,}`)
)

func maskEmail(e string) string {
	at := strings.IndexByte(e, '@')
	if at <= 0 {
		return "[REDACTED_EMAIL]"
	}
	return e[:1] + "***" + e[at:]
}

func maskDigits(d string) string {
	if len(d) <= 4 {
		return d
	}
	return strings.Repeat("*", len(d)-4) + d[len(d)-4:]
}
