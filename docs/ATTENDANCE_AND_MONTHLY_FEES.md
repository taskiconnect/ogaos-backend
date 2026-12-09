# Quick sale shortcuts, staff attendance and monthly customer fees

Migrations: `000028_staff_attendance`, `000029_recurring_customer_fees`.
Both features sit behind entitlements that already exist in the catalogue
(`attendance`, `recurring_fees`, Premium only). They are still marked
**coming soon**; switch each to *available* in Admin → Packages when you
release it. Until then the API answers `FEATURE_COMING_SOON` and the
dashboard shows the "coming soon" screen.

Writes under `/attendance` and `/fees` go through `DurableWrites`, like
sales: they need an `X-Idempotency-Key` (the frontend adds it), run in one
transaction with the stored response, and every `store_id` / `customer_id`
in the body is checked against the business.

## Quick sale shortcuts

`GET /api/v1/sales/shortcuts` (owner, staff) returns:

- `products`: up to 8 products sold most in the last 30 days (active only).
- `customers`: the 8 most recent customers (last 90 days) with their last
  order at today's prices (`last_items`), for one-tap repeat sales.

The Sell screen records sales through the existing `POST /sales`.

## Staff attendance

Tables: `attendance_settings` (hours per business), `attendance_records`
(one per staff member per business per day), `attendance_amendments`
(append-only log of owner changes).

Rules (Africa/Lagos):

- A check-in belongs to the Lagos calendar day it happened on.
- Late = arrived after opening time + grace minutes; the late minutes count
  from opening time (08:00 opening, 15 min grace: 08:14 on time, 08:20 is
  20 minutes late).
- Left early = checked out before closing time.
- Each record stores the hours that applied that day, so changing the
  business hours later does not rewrite history.

Protection:

- `UNIQUE (business_id, user_id, work_date)`; a second check-in returns the
  existing record instead of creating a duplicate.
- Staff can only check themselves in and out. Only the owner can add a day,
  change a record, set hours or see the whole team.
- A database trigger stops a record changing its staff member, business or
  day, stops deletion (except when the business or user is deleted), and
  requires `version` to go up by one on every change. The API also checks
  the version the owner was editing (stops two people overwriting each other).
- Every owner change needs a reason and writes the before and after values to
  `attendance_amendments`, which a trigger makes append-only.

Endpoints (`/api/v1/attendance`):

| Method | Path | Who |
|---|---|---|
| GET | `/today` | everyone (owner also gets `team`) |
| POST | `/check-in` `{store_id?, notes?}` | everyone, for themselves |
| POST | `/check-out` `{notes?}` | everyone, for themselves |
| GET | `/records?from&to&user_id&store_id` | owner (all), staff (own) |
| GET | `/summary?from&to` | owner |
| GET/PUT | `/settings` | read: everyone; write: owner |
| POST | `/records` `{user_id, work_date, status, check_in_at?, check_out_at?, notes?, reason}` | owner |
| PATCH | `/records/:id` `{version, status?, check_in_at?, check_out_at?, clear_check_out?, notes?, reason}` | owner |
| GET | `/records/:id/amendments` | owner |

Statuses: `present`, `absent`, `leave`, `off`. Periods are limited to three months.

## Monthly customer fees

Tables: `fee_agreements`, `fee_bills` (`UNIQUE (agreement_id, period)`, so
one bill per month), `fee_payments` (append-only; a mistake is undone with a
reversal row, and each payment can be reversed once).

- A trigger on `fee_payments` keeps the bill's `amount_paid` and status
  (`open`, `part_paid`, `paid`) in step; a CHECK stops payments above the
  bill amount. "Overdue" is worked out when reading (unpaid and past due).
- Due day 29–31 moves to the month's last day in shorter months.
- Creating an agreement bills every month from the first month (up to 12
  months back) to the current month. After that the daily job at 00:00 Lagos
  creates each new month's bill; it also runs at start-up to catch up.
  Paused agreements and removed customers are not billed; resuming bills the
  current month. Amount changes apply to bills not yet created.
- Reminders (same job): `remind_days_before` days before the due date, on
  the due date, the day after, then weekly for eight weeks. The owner gets
  one in-app message and email per day listing all bills that need
  attention; the customer is emailed only if `remind_customer` is on and they
  have an email address. Bills are locked and the balance re-read just
  before sending, so a bill paid a moment earlier gets no reminder. No SMS
  or WhatsApp.
- Payments are recorded by the owner or staff (cash, transfer, POS, card,
  other). Only the owner sets up, changes, pauses, cancels or reverses.
  OgaOS does not debit customers.

Endpoints (`/api/v1/fees`): `GET/POST /agreements`, `GET/PATCH
/agreements/:id`, `GET /bills?period=YYYY-MM&status=paid|part_paid|open|overdue|unpaid`,
`GET /bills/:id`, `POST /bills/:id/payments`, `POST /payments/:id/reverse`
`{reason}`, `GET /summary?period=YYYY-MM`. Amounts are in kobo.
