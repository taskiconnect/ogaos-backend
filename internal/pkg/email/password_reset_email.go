// internal/pkg/email/password_reset_email.go
// Same package and directory as email.go — uses its unexported send().
package email

import (
	"fmt"
	"html"
	"log"
	"net/url"
	"strings"
)

// SendPasswordResetEmail sends the reset link. The link lands directly on the
// frontend's set-new-password page: {frontendURL}/auth/reset-password?token=...
func SendPasswordResetEmail(to, firstName, token, frontendURL string, ttlMinutes int) {
	link := fmt.Sprintf("%s/auth/reset-password?token=%s",
		strings.TrimRight(frontendURL, "/"), url.QueryEscape(token))
	safeLink := html.EscapeString(link)
	name := html.EscapeString(firstName)

	body := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Reset your password</h2>
			<p>Hi %s,</p>
			<p>We received a request to reset the password for your OgaOs account. Click the button below to choose a new one.</p>
			<p>
				<a href="%s" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Set a new password</a>
			</p>
			<p>Or copy this link into your browser:</p>
			<p style="word-break: break-all;">%s</p>
			<p>This link expires in <strong>%d minutes</strong> and can only be used once.</p>
			<p>If you didn't ask for this, you can safely ignore this email — your password won't change.</p>
		</div>
	`, name, safeLink, safeLink, ttlMinutes)

	if err := send(to, "Reset your OgaOs password", body); err != nil {
		log.Printf("[EMAIL ERROR] SendPasswordResetEmail to %s: %v", to, err)
	}
}

// SendPasswordChangedEmail confirms a completed reset so the owner notices
// if someone else did it.
func SendPasswordChangedEmail(to, firstName, frontendURL string) {
	base := strings.TrimRight(frontendURL, "/")
	name := html.EscapeString(firstName)

	body := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Your password was changed</h2>
			<p>Hi %s,</p>
			<p>The password for your OgaOs account was just changed, and you were signed out on all devices.</p>
			<p>
				<a href="%s/auth/login" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Sign in</a>
			</p>
			<p>If this wasn't you, <a href="%s/auth/forgot-password">reset your password again</a> right away and contact support.</p>
		</div>
	`, name, html.EscapeString(base), html.EscapeString(base))

	if err := send(to, "Your OgaOs password was changed", body); err != nil {
		log.Printf("[EMAIL ERROR] SendPasswordChangedEmail to %s: %v", to, err)
	}
}
