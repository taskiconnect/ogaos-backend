package email

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const resendAPI = "https://api.resend.com/emails"

type resendAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content,omitempty"`
	ContentType string `json:"content_type,omitempty"`
}

type resendPayload struct {
	From        string             `json:"from"`
	To          []string           `json:"to"`
	Subject     string             `json:"subject"`
	HTML        string             `json:"html"`
	Attachments []resendAttachment `json:"attachments,omitempty"`
}

type Attachment struct {
	Filename    string
	Content     []byte
	ContentType string
}

func send(to, subject, bodyHTML string, attachments ...Attachment) error {
	return sendWithKey(to, subject, bodyHTML, "", attachments...)
}
func SendMessage(to, subject, bodyHTML, key string, attachments ...Attachment) error {
	return sendWithKey(to, subject, bodyHTML, key, attachments...)
}
func sendWithKey(to, subject, bodyHTML, key string, attachments ...Attachment) error {
	// TEMPORARY DEBUG LINE — remove once we confirm this function is reached
	// and that logs are actually visible in `fly logs`.

	apiKey := os.Getenv("RESEND_API_KEY")
	if apiKey == "" {
		log.Println("[EMAIL] RESEND_API_KEY is not set — email not sent")
		return fmt.Errorf("email delivery is not configured")
	}

	fromEmail := os.Getenv("EMAIL_FROM")
	if fromEmail == "" {
		return fmt.Errorf("EMAIL_FROM is required")
	}

	payload := resendPayload{
		From:    fromEmail,
		To:      []string{to},
		Subject: subject,
		HTML:    Layout(subject, bodyHTML),
	}

	if len(attachments) > 0 {
		payload.Attachments = make([]resendAttachment, 0, len(attachments))
		for _, a := range attachments {
			if len(a.Content) == 0 {
				continue
			}
			contentType := a.ContentType
			if strings.TrimSpace(contentType) == "" {
				contentType = "application/octet-stream"
			}

			payload.Attachments = append(payload.Attachments, resendAttachment{
				Filename:    a.Filename,
				Content:     base64.StdEncoding.EncodeToString(a.Content),
				ContentType: contentType,
			})
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal email payload: %w", err)
	}

	req, err := http.NewRequest("POST", resendAPI, bytes.NewBuffer(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("failed to send email: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("resend API error: status %d", resp.StatusCode)
	}

	log.Print("[EMAIL] Provider accepted email")
	return nil
}

// ─── Auth ─────────────────────────────────────────────────────────────────────

// SendVerificationEmail sends an account verification email to a new business owner.
func SendVerificationEmail(to, token, frontendURL, businessName string) {
	businessName = html.EscapeString(businessName)

	link := fmt.Sprintf("%s/auth/verify-email?token=%s", strings.TrimRight(frontendURL, "/"), token)
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Welcome to OgaOs, %s!</h2>
			<p>Please verify your email address to activate your account.</p>
			<p>
				<a href="%s" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Verify Email</a>
			</p>
			<p>Or copy this link into your browser:</p>
			<p>%s</p>
			<p>This link expires in 48 hours.</p>
			<p>If you did not create an account, please ignore this email.</p>
		</div>
	`, businessName, link, link)

	if err := send(to, "Verify your OgaOs account", html); err != nil {
		log.Printf("[EMAIL ERROR] SendVerificationEmail to %s: %v", to, err)
	}
}

// SendStaffInvitationEmail sends an invitation email to a new staff member.
func SendStaffInvitationEmail(to, token, frontendURL, businessName string) {
	businessName = html.EscapeString(businessName)

	link := fmt.Sprintf("%s/auth/verify-email?token=%s", strings.TrimRight(frontendURL, "/"), token)
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>You've been invited to join %s on OgaOs</h2>
			<p>Your employer has created an account for you. Click below to verify your email and get started.</p>
			<p>
				<a href="%s" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Accept Invitation</a>
			</p>
			<p>Or copy this link into your browser:</p>
			<p>%s</p>
			<p>This link expires in 48 hours.</p>
			<p>Your password was set by your employer — ask them for it to log in.</p>
		</div>
	`, businessName, link, link)

	if err := send(to, fmt.Sprintf("You're invited to join %s on OgaOs", businessName), html); err != nil {
		log.Printf("[EMAIL ERROR] SendStaffInvitationEmail to %s: %v", to, err)
	}
}

// ─── Recruitment ──────────────────────────────────────────────────────────────

// SendAssessmentLink sends the timed assessment URL to a job applicant.
func SendAssessmentLink(to, applicantName, jobTitle, businessName, assessmentURL string, timeLimitMinutes int) {
	subject := fmt.Sprintf("Complete your assessment for %s at %s", jobTitle, businessName)
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Assessment: %s</h2>
			<p>Hi %s,</p>
			<p>Thank you for applying to <strong>%s</strong> at <strong>%s</strong>.</p>
			<p>You have been invited to complete an aptitude assessment. Please note:</p>
			<ul>
				<li>Time limit: <strong>%d minutes</strong></li>
				<li>This link expires in <strong>24 hours</strong></li>
				<li>Once you start, the timer begins and cannot be paused</li>
			</ul>
			<p>
				<a href="%s" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Start Assessment</a>
			</p>
			<p>Good luck!</p>
		</div>
	`, jobTitle, applicantName, jobTitle, businessName, timeLimitMinutes, assessmentURL)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendAssessmentLink to %s: %v", to, err)
	}
}

// SendAssessmentResult notifies an applicant of their pass/fail outcome.
func SendAssessmentResult(to, applicantName, jobTitle, businessName string, passed bool) {
	businessName = html.EscapeString(businessName)

	var subject, heading, detail string

	if passed {
		subject = fmt.Sprintf("Assessment passed — %s at %s", jobTitle, businessName)
		heading = "Congratulations — you passed!"
		detail = "The hiring team will review your application and be in touch if you are shortlisted for the next stage."
	} else {
		subject = fmt.Sprintf("Assessment result — %s at %s", jobTitle, businessName)
		heading = "Thank you for completing the assessment."
		detail = "Unfortunately, you did not meet the pass threshold for this assessment. We encourage you to keep developing your skills and apply for future openings."
	}

	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>%s</h2>
			<p>Hi %s,</p>
			<p>%s</p>
		</div>
	`, heading, applicantName, detail)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendAssessmentResult to %s: %v", to, err)
	}
}

// ─── Digital Store ────────────────────────────────────────────────────────────

// SendDigitalProductAccess emails the signed download link to a buyer after payment.
func SendDigitalProductAccess(to, buyerName, productTitle, businessName, downloadURL string) {
	subject := fmt.Sprintf("Your purchase: %s from %s", productTitle, businessName)
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Your download is ready</h2>
			<p>Hi %s,</p>
			<p>Thank you for purchasing <strong>%s</strong> from <strong>%s</strong>.</p>
			<p>
				<a href="%s" style="background-color:#16a34a;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Download Now</a>
			</p>
			<p>This link is personal to you — please do not share it.</p>
		</div>
	`, buyerName, productTitle, businessName, downloadURL)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendDigitalProductAccess to %s: %v", to, err)
	}
}

// SendPayoutNotification tells a business owner their digital store payout has been sent.
func SendPayoutNotification(to, ownerName, productTitle string, amountKobo int64) {
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Payout sent</h2>
			<p>Hi %s,</p>
			<p>A payout of <strong>%s</strong> for your sale of <strong>%s</strong> has been sent to your registered bank account.</p>
			<p>It should arrive within 1 business day. Contact support if you have any issues.</p>
		</div>
	`, ownerName, formatKobo(amountKobo), productTitle)

	if err := send(to, "Payout sent — OgaOs", html); err != nil {
		log.Printf("[EMAIL ERROR] SendPayoutNotification to %s: %v", to, err)
	}
}

// SendPayoutFailed tells a business owner their payout failed and they need to act.
func SendPayoutFailed(to, ownerName, productTitle string, amountKobo int64, reason string) {
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Payout failed</h2>
			<p>Hi %s,</p>
			<p>We were unable to send your payout of <strong>%s</strong> for <strong>%s</strong>.</p>
			<p><strong>Reason:</strong> %s</p>
			<p>Please log in to your OgaOs dashboard to check or update your bank account details.</p>
		</div>
	`, ownerName, formatKobo(amountKobo), productTitle, reason)

	if err := send(to, "Payout failed — action required", html); err != nil {
		log.Printf("[EMAIL ERROR] SendPayoutFailed to %s: %v", to, err)
	}
}

// ─── Invoices & Receipts ─────────────────────────────────────────────────────

// SendInvoice emails an invoice view link to a customer and optionally attaches the PDF.
func SendInvoice(
	to string,
	customerName string,
	businessName string,
	invoiceNumber string,
	viewURL string,
	pdf []byte,
	pdfFilename string,
) {
	customerName = html.EscapeString(customerName)
	businessName = html.EscapeString(businessName)

	subject := fmt.Sprintf("Invoice %s from %s", invoiceNumber, businessName)

	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto; color: #111827;">
			<h2 style="margin-bottom: 12px;">Invoice from %s</h2>
			<p>Hi %s,</p>
			<p>Please find your invoice <strong>%s</strong> below.</p>
			<p style="margin: 24px 0;">
				<a href="%s" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">View Invoice</a>
			</p>
			<p>A PDF copy of this invoice is also attached to this email for your records.</p>

			<div style="display:none;visibility:hidden;max-height:0;overflow:hidden;opacity:0;mso-hide:all;">
				<p>Or copy this link into your browser:</p>
				<p style="word-break: break-word;">%s</p>
			</div>

			<hr style="margin: 24px 0; border: 0; border-top: 1px solid #E5E7EB;">
			<p style="margin:0; font-size:12px; color:#6B7280;">Powered by <strong style="color:#111827;">OgaOs</strong></p>
		</div>
	`, businessName, customerName, invoiceNumber, viewURL, viewURL)

	var attachments []Attachment
	if len(pdf) > 0 {
		filename := strings.TrimSpace(pdfFilename)
		if filename == "" {
			filename = strings.ReplaceAll(invoiceNumber, " ", "-") + ".pdf"
		}
		attachments = append(attachments, Attachment{
			Filename:    filename,
			Content:     pdf,
			ContentType: "application/pdf",
		})
	}

	if err := send(to, subject, html, attachments...); err != nil {
		log.Printf("[EMAIL ERROR] SendInvoice to %s: %v", to, err)
	}
}

// SendReceipt emails a receipt view link to a customer after a completed sale.
func SendReceipt(to, customerName, businessName, receiptNumber, viewURL string) {
	subject := fmt.Sprintf("Receipt %s from %s", receiptNumber, businessName)
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Receipt from %s</h2>
			<p>Hi %s,</p>
			<p>Thank you for your purchase. Your receipt <strong>%s</strong> is ready.</p>
			<p>
				<a href="%s" style="background-color:#16a34a;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">View Receipt</a>
			</p>
			<p>Or copy this link: %s</p>
		</div>
	`, businessName, customerName, receiptNumber, viewURL, viewURL)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendReceipt to %s: %v", to, err)
	}
}

// ─── Subscription ─────────────────────────────────────────────────────────────

// SendSubscriptionExpiring warns the owner 3 days before renewal.
func SendSubscriptionExpiring(to, ownerName, plan, renewalDate string) {
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Subscription renewal reminder</h2>
			<p>Hi %s,</p>
			<p>Your <strong>%s plan</strong> subscription renews on <strong>%s</strong>.</p>
			<p>To manage your subscription, visit your OgaOs dashboard.</p>
		</div>
	`, ownerName, plan, renewalDate)

	if err := send(to, "Your OgaOs subscription renews in 3 days", html); err != nil {
		log.Printf("[EMAIL ERROR] SendSubscriptionExpiring to %s: %v", to, err)
	}
}

// SendSubscriptionExpired notifies the owner when their subscription lapses.
func SendSubscriptionExpired(to, ownerName, plan string) {
	html := fmt.Sprintf(`
		<div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
			<h2>Subscription expired</h2>
			<p>Hi %s,</p>
			<p>Your <strong>%s plan</strong> has expired. Some features on your dashboard are now locked.</p>
			<p>
				<a href="https://app.ogaos.com/billing" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Renew Now</a>
			</p>
		</div>
	`, ownerName, plan)

	if err := send(to, "Your OgaOs subscription has expired", html); err != nil {
		log.Printf("[EMAIL ERROR] SendSubscriptionExpired to %s: %v", to, err)
	}
}

// SendAdminOTPEmail sends the OTP code to admin's email.
func SendAdminOTPEmail(to, firstName, otp string) {
	subject := "Your OgaOs Admin Login Code"
	html := fmt.Sprintf(`
        <div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
            <h2>Admin Login Verification</h2>
            <p>Hi %s,</p>
            <p>You've requested to log in to the OgaOs admin panel. Use the code below to complete your login:</p>
            <div style="background-color: #f3f4f6; padding: 20px; text-align: center; font-size: 32px; letter-spacing: 5px; font-weight: bold; border-radius: 8px; margin: 20px 0;">
                %s
            </div>
            <p>This code will expire in <strong>5 minutes</strong>.</p>
            <p>If you didn't request this login, please ignore this email and ensure your account is secure.</p>
            <hr style="margin: 20px 0;">
            <p style="color: #6b7280; font-size: 12px;">This is an automated message from OgaOs. Please do not reply to this email.</p>
        </div>
    `, firstName, otp)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendAdminOTPEmail to %s: %v", to, err)
	}
}

// SendAdminPasswordSetupEmail sends password setup link to new admin.
func SendAdminPasswordSetupEmail(to, firstName, token, frontendURL string) {
	link := fmt.Sprintf("%s/admin/setup-password?token=%s", strings.TrimRight(frontendURL, "/"), token)
	subject := "Set Up Your OgaOs Admin Account"
	html := fmt.Sprintf(`
        <div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
            <h2>Welcome to OgaOs Admin Panel</h2>
            <p>Hi %s,</p>
            <p>An admin account has been created for you. Please click the button below to set up your password:</p>
            <p>
                <a href="%s" style="background-color:#4F46E5;color:white;padding:12px 24px;text-decoration:none;border-radius:6px;display:inline-block;">Set Up Password</a>
            </p>
            <p>Or copy this link into your browser:</p>
            <p>%s</p>
            <p>This link will expire in <strong>24 hours</strong>.</p>
            <p>If you didn't request this, please contact your system administrator.</p>
        </div>
    `, firstName, link, link)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendAdminPasswordSetupEmail to %s: %v", to, err)
	}
}

// SendBusinessPayoutOTP sends the payout-account verification code to the business owner's email.
func SendBusinessPayoutOTP(to, firstName, otpCode, bankName, accountNumber string) {
	masked := accountNumber
	if len(masked) > 4 {
		masked = strings.Repeat("*", len(masked)-4) + masked[len(masked)-4:]
	}

	subject := "Verify your payout account on OgaOs"
	html := fmt.Sprintf(`
        <div style="font-family: Arial, sans-serif; max-width: 600px; margin: 0 auto;">
            <h2>Payout Account Verification</h2>
            <p>Hi %s,</p>
            <p>You're trying to add or update your payout account on OgaOs.</p>
            <p><strong>Bank:</strong> %s</p>
            <p><strong>Account:</strong> %s</p>
            <p>Use the OTP below to confirm this action:</p>
            <div style="background-color: #f3f4f6; padding: 20px; text-align: center; font-size: 32px; letter-spacing: 5px; font-weight: bold; border-radius: 8px; margin: 20px 0;">
                %s
            </div>
            <p>This code will expire in <strong>5 minutes</strong>.</p>
            <p>If you did not request this, please log in to your OgaOs dashboard and review your account activity.</p>
        </div>
    `, firstName, bankName, masked, otpCode)

	if err := send(to, subject, html); err != nil {
		log.Printf("[EMAIL ERROR] SendBusinessPayoutOTP to %s: %v", to, err)
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func formatKobo(kobo int64) string {
	naira := kobo / 100
	rem := kobo % 100
	return fmt.Sprintf("₦%d.%02d", naira, rem)
}
func Layout(subject, body string) string {
	lower := strings.ToLower(body)
	if i := strings.Index(lower, "<body"); i >= 0 {
		if j := strings.Index(lower[i:], ">"); j >= 0 {
			body = body[i+j+1:]
			if k := strings.Index(strings.ToLower(body), "</body>"); k >= 0 {
				body = body[:k]
			}
		}
	}
	return `<!doctype html><html><body style="margin:0;background:#eef2f6;color:#182337;font:16px Arial,sans-serif"><table role="presentation" width="100%"><tr><td align="center" style="padding:24px 12px"><table role="presentation" width="100%" style="max-width:640px;background:white;border-radius:16px;overflow:hidden"><tr><td style="padding:28px;background:#102d4f;color:white"><b style="font-size:26px">OgaOS</b><div style="margin-top:12px">` + html.EscapeString(subject) + `</div></td></tr><tr><td style="padding:28px;line-height:1.7">` + body + `</td></tr><tr><td style="padding:20px 28px;background:#f4f7fb;color:#64748b;font-size:12px">OgaOS · Your business, organised.<br>Open your dashboard for account updates and support.</td></tr></table></td></tr></table></body></html>`
}
