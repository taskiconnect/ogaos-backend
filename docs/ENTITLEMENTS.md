# Packages and feature access (Phase 4)

**Rule:** the backend decides whether a business may use a feature. The frontend reads the same rules to show or hide things. Hiding something in the frontend is never what stops a user.

## 1. What changed

| Before | Now |
|---|---|
| Package contents hard-coded in Go (`PlanFeatures`, `PlanLimits`), in the frontend (`PlanAccess`, `planSupportsFeature`, `PLAN_META` prices) and in admin modals, with differences between them. | Packages, features, limits and prices are rows in the database. One resolver (`internal/entitlement`) answers "may this business use X?". |
| "Custom" meant "everything, unlimited", with no price. | A Custom package is built per business: chosen features, chosen limits, per-feature prices or an agreed total, billing period, activate now or pay at checkout. |
| An expired subscription returned "expired" for every guarded route, including Free tools. | An expired business falls back to Free rules. The dashboard and Free tools keep working; paid features show "renew". |
| No way to switch off one feature for one business. | Admins can suspend and reactivate any feature per business. |
| No history of subscription changes. | Every change (payment, coupon, admin action, expiry, grace period, package edits) goes to an append-only audit log. The database refuses to update or delete its rows. |
| Grace period column existed but was never used. | Each package has a grace period setting (0–30 days). The daily job moves expired subscriptions into grace, then to expired. |

## 2. Data model (migration `000025_feature_entitlements`)

```
features ───────────────┐ key, name, kind (feature|limit), status (available|coming_soon|retired),
   ▲                    │ suggested add-on price
   │                    │
plan_entitlements ──► plans          code, name, monthly_price (kobo), is_public, is_custom, grace_days
   (plan, feature, limit_value)          ▲
                                         │ FK subscriptions.plan → plans.code
subscriptions (one per business) ────────┘ + custom_monthly_price, billing_period_months
   │
business_entitlements (business, feature)   enabled = grant, suspended = switched off,
   │                                         limit_value, monthly_price, note, updated_by
subscription_audit_log                       append-only (DB trigger), no FK so history outlives deletion
```

- Limits are features of kind `limit` (`limit.staff`, `limit.stores`, `limit.products`, `limit.customers`, `limit.sales_per_month`, `limit.products_per_month`). The value -1 means unlimited. A limit a package doesn't list means "not limited".
- A row in `business_entitlements` must do something (`CHECK (enabled OR suspended)`).
- Money is stored in kobo (`bigint`), like everywhere else in OgaOS.

### How access is decided (`entitlement.Resolve`)

1. If the subscription isn't active (expired, cancelled, past its grace period), the business gets Free rules.
2. The package's features and limits apply.
3. Per-business grants (Custom packages, or extras on a standard package) apply while the subscription is active.
4. Suspensions always apply.
5. Features marked `coming_soon` or `retired` are never usable, even when a package includes them. A `coming_soon` feature switches on for everyone whose package includes it as soon as an admin marks it available.

## 3. Migrating existing customers

The migration is designed so **nobody's access changes**:

- **Free, Growth and Pro** are seeded with exactly the features and limits the old code enforced, at today's prices (₦0 / ₦1,850 / ₦4,500).
- **Businesses on the old Custom plan** get every currently available feature granted individually, with unlimited limits. That is what "custom" meant before. Their price is not set; set it from the business's admin page when you next bill them.
- **Premium (₦6,500)** is created **hidden from checkout**. Turn on "Offer this package at checkout" in Admin → Packages when you are ready to sell it (see the pricing review below).
- A `migrated_to_entitlements` entry is written to each paid business's history.
- If any subscription has a plan code the migration doesn't recognise, it **stops and changes nothing**, rather than guessing.
- I tested it on PostgreSQL 16 with sample data: up, down, up again, and the stop-on-unknown-plan case inside a single transaction (which is how golang-migrate runs it).

The down migration keeps everyone's plan code but moves `premium` subscriptions to `pro`, and it discards Custom configuration and history. Export those first if you ever need to roll back.

## 4. API

| Who | Endpoint | Purpose |
|---|---|---|
| Anyone | `GET /api/v1/public/plans` | Packages offered at checkout, with prices, features and limits. Cached for 5 minutes in browsers. |
| Business | `GET /api/v1/subscriptions/entitlements` | What this business can use now, plus its renewal price. |
| Business | `POST /api/v1/subscriptions/initiate` with `plan: "custom"` | Pay for a Custom package an admin has configured. The price always comes from the server. |
| Super admin, support, finance | `GET /admin/catalog`, `GET /admin/catalog/history` | View packages and features. |
| Super admin | `PATCH /admin/catalog/features/:key` | Name, description, status, suggested add-on price. |
| Super admin | `PATCH /admin/catalog/plans/:code` | Name, description, price, offered at checkout, grace days. |
| Super admin | `PUT /admin/catalog/plans/:code/entitlements` | Replace a standard package's features and limits. |
| Super admin, support, finance | `GET /admin/businesses/:id/entitlements`, `…/subscription-history` | One business's package, features, price and history. |
| Super admin, finance | `PUT /admin/businesses/:id/custom-subscription` | Create or change a Custom package. |
| Super admin | `PATCH /admin/businesses/:id/features/:key` | Suspend or reactivate one feature. |

Every change requires a reason (at least 3 characters). It runs in a transaction that locks the business, and the audit entry is written in the same transaction.

Error codes added to the Phase 9 list: `FEATURE_SUSPENDED` and `FEATURE_COMING_SOON`. Package gates keep returning `upgrade_required`, `feature`, `current_plan` and `required_plan`. `required_plan` is now worked out from the database: it's the cheapest package offered at checkout that includes the feature.

## 5. Adding a new feature (attendance, loyalty, …)

1. The feature already exists in `features` as `coming_soon`, and Premium already includes it.
2. Build the API routes and wrap them with `middleware.RequireFeature(db, entitlement.Attendance)`. If the feature has limits, add them to `limitSpecs` in `middleware/entitlement.go`.
3. Add the dashboard section to `SECTION_FEATURE` in `src/features/dashboard/PlanAccess.tsx`.
4. Release. Then, in Admin → Packages → Features, mark it **Available**. Every business whose package includes it gets it at once, with no extra deploy.
5. To also put it in Growth or Pro, tick it under that package's "Features and limits". This applies to everyone on that package immediately.

## 6. Package decisions (4 December 2026, migration `000026_package_decisions`)

| # | Decision | What the system does |
|---|---|---|
| 1 | Public business profile is free; verification and custom domain are Pro and above. | Free and Growth now officially include the public profile, which they already had in practice. An admin can only verify a business whose package includes verification. A verified business that drops below Pro keeps the badge on record, but the public directory and its profile page hide it until it upgrades again. Custom domain has no code yet; when it's built, it must be wrapped in `RequireFeature(db, entitlement.CustomDomain)`. |
| 2 | Branches are Pro and above. | Growth no longer lists "3 store branches". |
| 3 | Premium goes on sale once two new features are live. | Premium stays hidden. Admin → Packages → Premium → "Offer this package at checkout" when ready. |
| 4 | New features are Premium-only. | Unchanged: the six new features are included only in Premium. |
| 5 | One day's grace before paid features stop. | Growth, Pro, Premium and Custom have `grace_days = 1`. When a period ends, the daily job moves the subscription to "grace period" for one day, emails the owner, then expires it. |

Priority support was not part of these decisions. It stays listed as Pro and above. It's a service promise, not something the app checks.

Each decision is recorded in the change history as a system entry.

### Pricing reference

| Package | Price/month | Staff | Branches | Products | Customers | Grace |
|---|---:|---:|---:|---:|---:|---:|
| Free | ₦0 | 0 | main store only | 5 new/month | 0 | 0 days |
| Growth | ₦1,850 | 5 | main store only | 100 | 500 | 1 day |
| Pro | ₦4,500 | 10 | Unlimited | Unlimited | Unlimited | 1 day |
| Premium (hidden) | ₦6,500 | Unlimited | Unlimited | Unlimited | Unlimited | 1 day |

Points from the earlier review that are still open, as suggestions only:
- Free businesses can't save customer records at all.
- Annual billing costs 12× the monthly price, with no discount.
- No feature has a suggested Custom price yet. Set these in Admin → Packages → Features before the first Custom quote.

## 7. Engineering notes

- **Cost per request:** a gated request does two indexed lookups: the subscription row (unique on `business_id`) and the business's entitlement rows (primary key prefix). The catalogue is held in memory for 60 seconds, so no Redis is needed. Results are cached per request, so a route with both a feature check and a limit check resolves once.
- **Freshness:** suspensions, expiry and payments take effect on the next request. Package edits take effect immediately on the API instance that made them, and within 60 seconds on other instances.
- **Tenant isolation:** the business ID always comes from the signed-in session (JWT), never from the request body. Admin endpoints take the business ID from the path and require platform-admin roles.
- **Payments:** the price is always computed on the server from `plans` or the business's Custom configuration; any amount the client sends is ignored. Custom checkout only works once an admin has configured a priced Custom package for that business. Activation stays idempotent and webhook-driven, as before.
- **Leaving Custom:** when a business pays for or is given a standard package, its Custom grants are removed, so they don't carry over as free extras. Suspensions are kept.

## 8. Tests

- `go test ./internal/entitlement` covers the resolution rules: active and expired packages, grace periods, coming-soon and retired features, Custom packages and their pricing, suspensions, extras, unknown features and having no subscription.
- I ran the migration and every hand-written SQL statement in `entitlement/admin.go` against PostgreSQL 16. That run caught and fixed a bug in "reactivate feature".
- **Not run here:** the full `go build` and the HTTP and integration tests, because Go module downloads are blocked in this environment. The new and changed packages were type-checked against signature-accurate stand-ins for gin and gorm. Run `go build ./... && go test ./...`, then apply migration 25 to a copy of production data before deploying.
- `internal/integration/platform_test.go` needs migration 25 applied to its test database.
