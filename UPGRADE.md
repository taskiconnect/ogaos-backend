# OgaOS backend upgrade — migration 000023

This is the complete backend project based on your uploaded working backend, whose final migration was 000022. The frontend is being delivered separately. Do not deploy this backend under an old frontend without adding the required idempotency header described below.

## Upgrade order

1. Back up the database and test the upgrade against a separate database copy first.
2. Install Go 1.26.9 or newer. Keep your real `.env` outside the ZIP and copy the required settings from `.env.example`. Do not overwrite production credentials with example values.
3. Confirm `SELECT version, dirty FROM schema_migrations;` returns version 22 and `dirty = false` on the existing database. If it does not, investigate the actual state; do not force a migration version.
4. From the backend root, run:

```powershell
go mod download
go run ./cmd/migrate -direction up -steps 1
go run ./cmd/api
```

This adds migration 000023. Existing migrations 000001–000022 are unchanged. For a completely empty test database only, run `go run ./cmd/migrate -direction up` to apply all migrations. Do not run seed/reset commands against your live database.

5. Deploy the matching frontend changes before routing real users to the updated API.
6. Configure verified Resend credentials and `EMAIL_FROM`, then set `DISABLE_BACKGROUND_WORKERS=false` in the production process that runs jobs. Leave it true during local development if the database contains real customer records.

API and standalone worker both start the existing scheduler. Use only one payout scheduler instance: the legacy payout worker has not been redesigned for multiple concurrent replicas. Daily subscription notifications and email queue claiming have database safeguards against duplicate work across replicas.

## Required frontend/API contract

JSON mutations under `/sales`, `/debts`, `/invoices`, `/products`, `/customers`, `/expenses`, `/stores`, `/admin/messages`, and `/subscriptions/initiate` require `X-Idempotency-Key: <UUID>`.

Generate a new UUID for a new user action. Keep and reuse the same UUID and identical request body after a timeout or lost response. Do not generate a new UUID when retrying an uncertain payment. Successful requests are persisted with their response in the same transaction as the business changes. An identical retry replays that response; using a key with changed data returns 409. GET and multipart requests do not require the key. This implementation does not apply generic idempotency to every legacy endpoint.

A queued receipt or invoice means its delivery request is stored. It does not mean the provider has delivered the email. Email transport uses a 15-second timeout and a persistent outbox. The queue tries at most five times within 23 hours using a stable provider idempotency key. Failed messages require operational review; there is no automatic SMS/WhatsApp fallback.

## What changed

- Sales, debt repayments, invoice payments and related writes share a database transaction with the saved response. Per-business locking serializes these writes, including concurrent stock updates.
- New sale debts carry `sale_id`. Paying that debt updates its linked sale, debt, customer balance, payment history and ledger together. Overpayments and insufficient stock are rejected.
- Migration 000023 backfills only unambiguous legacy sale/debt matches. Ambiguous historical records remain unlinked and need reconciliation before accepting repayment on them; no historical financial amounts are guessed or rewritten.
- Paid access checks expiry timestamps on requests. A stale `active` status no longer permits expired paid access. The main dashboard and subscription page remain accessible through their existing read endpoints.
- Subscription processing runs at **00:00 Africa/Lagos** and performs a once-per-day catch-up at startup. A database marker prevents repeat notifications for that run. Owners receive inbox/email expiry reminders and expiry notices. Paid same-plan early renewal preserves remaining time, and repeated completed payment references do not extend access twice.
- Email queue delivery runs once a minute when enabled; the existing payout worker still runs every ten minutes. These are separate from the once-daily subscription check.
- Both SMS and WhatsApp reminder sending remain disabled. `/debts/:id/reminder` explicitly returns 503 with a disabled message. No provider credentials or paid messaging integrations were added.
- Admin messaging supports one user, selected users, or all active users, with a recipient preview/confirmation, formatted documents, optional email, sent-message counts and a user inbox/read state. There is no scheduled-send or server-side draft feature in this release.
- Super administrators can suspend, close or reactivate businesses after password confirmation and a reason. Permanent deletion requires a closed business with no protected financial records and an exact-name confirmation. Shared user identities are retained. This is a business-account deletion flow, not a blanket delete-everything user erasure tool.
- Email templates share a navy OgaOS frame; receipt and invoice emails use the same presentation. Receipts/invoices can be queued transactionally; invoice PDFs remain attached.
- Security additions include current database membership/admin checks, shared database request limits with 429 responses, bounded request sizes, tenant reference validation, restricted image signatures/sizes, strict user-token issuer checks, bounded password-hash parameters, explicit CORS origins, webhook secret/body checks and safer public error messages.
- Connection pool defaults are reduced to 15 open / 3 idle connections per process. Message delivery inserts are batched rather than one insert per recipient. Dependencies and the container toolchain are updated.

## Subscription catalogue

Checkout prices remain Growth **₦1,850/month** and Pro **₦4,500/month**, billed for the selected number of months. There is no new automatic card-debit renewal implementation.

- Free: digital catalogue, up to five sales and five products created per month under existing middleware rules.
- Growth: sales/products, ledger, invoices, debt tracking, customers and staff management; configured limits are 5 staff, 100 products and 500 customers.
- Pro: Growth features plus recruitment, stores, identity/public profile, expenses, custom-domain and priority-support entitlement flags; 10 staff and unlimited configured products/stores/customers.
- Custom: support-managed entitlement. Self-submitted arbitrary pricing no longer grants custom access. Existing feature implementation availability is unchanged by entitlement flags.

## Notifications and security configuration

`PROXY_SHARED_SECRET` is optional and must be identical on backend and trusted frontend if used. The frontend can send `X-Oga-Client-IP`, `X-Oga-Client-Time` (Unix seconds), and `X-Oga-Client-Signature` (hex HMAC-SHA256 of `timestamp + "\n" + ip`). It must obtain the IP from a header overwritten by its trusted hosting edge. Never sign an arbitrary user-supplied forwarding header. Without this integration, login IP limits use the connecting proxy address, so users behind that proxy share the IP budget.

Authenticated budgets are 180 user requests/minute and 120 admin requests/minute. Authentication has additional endpoint limits and shared IP budgets. This is application throttling; network DDoS protection remains the hosting provider's responsibility.

The API must run over HTTPS in production with separate strong user/admin JWT secrets. No live database was accessed or migrated while preparing this package. This release is not a penetration-test certification; legacy payout and other unchanged modules retain their prior implementation.

## Verification

See VALIDATION.md for executed checks and limitations. Integration tests require a disposable, migrated database via `OGAOS_TEST_DATABASE_URL`; they insert synthetic records and must not be pointed at production.

Rollback is not an automatic production recovery procedure: migration 000023 down removes messaging/outbox/history tables and sale/debt links. Restore the tested application/database backup if an upgrade rollback is needed.
