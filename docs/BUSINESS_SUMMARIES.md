# Weekly and monthly business summaries, and admin message channels

## Business summaries

| | Weekly | Monthly |
|---|---|---|
| Covers | Sunday 00:00 to Saturday 23:59 | 1st 00:00 to the last day 23:59 |
| Published | Saturday at 23:55 | Last day of the month at 23:55 |
| Finalised | Recomputed after midnight so the last minutes count | Same |

All times are Africa/Lagos.

**Who sees them:** business owners only, because summaries show the business's finances. Staff don't see the Summaries menu, and the API returns 403 to them. The feature `business_reports` is included in every package (migration 27), so Free users get it too. It can be removed from a package or suspended for a business in Admin → Packages, like any other feature.

**Where users find them:**
- A pop-up ("Your weekly summary is ready") the next time the owner opens the dashboard, with "View summary", "Download PDF" and "Later". It shows once per summary.
- The notification bell, while the summary is new.
- **Summaries** in the sidebar: every past summary, each with View and Download PDF.

**What a summary contains:**
- Sales: value, number, average, amount collected and amount still owed, with the change on the previous period.
- Sales by day, payment methods, best-selling products and top customers.
- Sales by team member, shown when more than one person sells.
- Expenses by category and the change on the previous period.
- Estimated profit, using each product's current cost price. It is only shown when at least 80% of the sales value has a known cost price.
- New customers and customers who bought.
- Invoices issued, invoice payments, open invoice balances and overdue invoices.
- Debts owed to you and by you, and debt collections.
- Products to reorder.
- Up to six plain-language highlights.

**PDF:** made in the browser when the user taps Download, using `@react-pdf/renderer`, which loads only at that moment. There is no server PDF work and no file storage. The PDF uses Noto Sans (SIL Open Font License), cut down to Latin characters and ₦ so each font file is about 29 KB.

**Cost and reliability:**
- The job checks every 5 minutes. Most checks do one small query; after a period is final, an instance skips it entirely.
- Each summary takes about 20 indexed queries for one business. Migration 27 adds `(business_id, date)` indexes on sales, expenses, payments and customers.
- Summaries are stored as JSON (`business_reports`), so opening one is a single row read.
- After downtime, the most recent missing summaries are created on the next check.
- One summary per business per period, enforced by a unique key, so two servers can't create duplicates.
- On the first deploy, last week's and last month's summaries are created straight away, so owners see one immediately.

**Code:**
- `internal/reports/period.go`: period rules (unit tested).
- `internal/reports/data.go`: report shape and highlights (unit tested).
- `internal/reports/build.go`: the queries. All 19 were run against PostgreSQL 16 with sample data.
- `internal/reports/job.go`: generation and finalising.
- `internal/api/handlers/reports`: the API.
- Frontend: `src/features/reports`, `src/app/dashboard/reports`, `src/features/dashboard/DashboardPopups.tsx`.

**Assumption:** sale, expense and payment times are stored in UTC. That's how the code writes payment times and how a UTC server (Fly.io) writes the rest. If your server runs in another time zone, tell me and I'll adjust the period boundaries.

## Admin message channels

In Admin → Messages, choose:
- **In the app only:** the message goes to the user's Messages and the notification bell.
- **Email only:** the message is sent by email and nothing appears in the app.
- **In the app and by email.**
- **Show as a pop-up** (in-app messages only): the message opens on the user's screen the next time they use OgaOS, until they close it. Closing it marks it as read.

Migration 27 records the channel on each message. Older messages are marked as in-app, plus email if any email went out. Sent history shows the channel for each message.
