# OgaOS emails

Every email uses one layout (`internal/pkg/email/layout.go`): a dark header with
the OgaOS logo, a white card, an optional blue label above a large headline, an
optional blue button, and a footer with links to the Help centre and Privacy
policy. On phones the card fills the screen and the button goes full width.

## Sending addresses

| Address | Used for |
|---|---|
| `do-not-reply@ogaos.com` | Sign-in and verification links, password resets, admin and payout codes, staff invitations, receipts, invoices, fee bills, tickets, download links, payout notices, job application confirmations |
| `support@ogaos.com` | Renewal reminders, plan ended and expired notices, failed payouts, admin messages about accounts and billing |
| `customer@ogaos.com` | Welcome, new features, upgrade offers and win-back messages |

Set the addresses as Fly secrets once `ogaos.com` is verified in Resend:

```
fly secrets set -a ogaos-backend \
  EMAIL_FROM_NOREPLY="OgaOS <do-not-reply@ogaos.com>" \
  EMAIL_FROM_SUPPORT="OgaOS Support <support@ogaos.com>" \
  EMAIL_FROM_CUSTOMER="OgaOS <customer@ogaos.com>"
```

Until they are set, every email goes out from `EMAIL_FROM`, as before.

## Templates (Admin → Messages)

Templates live in `email_templates` (migration 31). Ten come built in:
renewal reminder, plan ended (grace days), subscription ended, payment received,
payment did not go through, welcome, upgrade to Premium, new feature (event
tickets), we miss you, and service notice. Admins can edit any template, save
new ones and delete their own.

Placeholders fill in for each person: `{{first_name}}`, `{{last_name}}`,
`{{business_name}}`, `{{plan}}`, `{{plan_price}}`, `{{period_end}}`,
`{{grace_end}}`. A button link that starts with `/` opens that OgaOS page.

The daily subscription job uses the `subscription_expiring`,
`subscription_grace` and `subscription_expired` templates, so editing them in
Admin → Messages changes the automatic emails too.

Audiences: people chosen by name, everyone, all business owners, owners whose
plan ends within 7 days, owners in grace days, owners whose plan expired,
owners on Free, and owners on a given plan.

Weekly and monthly summaries are not emailed. Owners see them on the dashboard.
