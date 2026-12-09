# OgaOS error handling (Phase 9)

**Principle:** engineers see the technical details; customers see clear explanations and know what to do next.

This document is the contract between the Go backend and the web frontend. The backend half is implemented in this repository. The frontend half is described below, with a reference helper in `docs/frontend/ogaos-errors.ts`.

## 1. How the backend is organised

| Layer | Where | What it does |
|---|---|---|
| Vocabulary | `internal/pkg/usererr` | Error codes, default messages, severities, the message catalogue, classification rules, log redaction, success messages. Standard library only, fully unit tested. |
| HTTP | `internal/pkg/errors` (`apperr`) | `Normalize` turns *any* error (validator, JSON, PostgreSQL, gorm, timeouts, provider failures, legacy `apperr.New`) into a safe error. `WriteError` logs it, records it for monitoring and writes the envelope. |
| Helpers | `internal/api/response` | `response.Err`, `BadRequestErr`, `NotFoundErr`, `InternalErr`… The old `BadRequest(c, msg)` style still works, but `msg` is now treated as untrusted. |
| Safety net | `internal/api/middleware/observability.go` | `RequestID`, `ResponseStandards` (panic recovery, rewrites any non-standard error body, adds success messages), `AccessLog`, `NoRoute`, and the admin error report. |
| Monitoring | `internal/pkg/errmonitor` | Counts failures by code, route and provider. Alerts on critical failures and recurring errors. |

Even a handler that still writes `c.JSON(500, gin.H{"message": err.Error()})` cannot leak anything. The response middleware replaces that body with the standard envelope and logs the original text.

## 2. Response format

### Errors

```json
{
  "success": false,
  "message": "Please check the information entered and correct the highlighted fields.",
  "error": {
    "code": "VALIDATION_FAILED",
    "message": "Please check the information entered and correct the highlighted fields.",
    "fields": {
      "phone_number": "Phone number is required.",
      "email": "Enter a valid email address."
    },
    "action": "fix_fields",
    "retryable": false,
    "request_id": "6f1c2a8e-…"
  }
}
```

- `message` is repeated at the top level so the current frontend keeps working unchanged.
- `fields` keys are the JSON field names the frontend sent, so inputs can be highlighted directly. Nested items use paths such as `items[0].quantity`.
- `request_id` also comes back in the `X-Request-ID` header. Show it in small print on page-level errors ("Reference: 6F1C2A8E") so support can find the log line.
- Plan-gate responses keep `upgrade_required`, `feature` and `limit` at the top level.

### Success

```json
{ "success": true, "message": "Sale recorded successfully.", "data": { … } }
```

Write operations on known routes always carry the standard message (see `usererr/success.go`). Read requests carry none.

## 3. Error codes

Switch on `error.code`, never on the message text or the HTTP status alone.

| Code | HTTP | Category | Severity | Action | Retry | Default message |
|---|---:|---|---|---|---|---|
| `ACCOUNT_SETUP_INCOMPLETE` | 401 | authentication | info | `none` |  | Your account setup is not complete. Please use the setup link sent to your email. |
| `ACCOUNT_UNAVAILABLE` | 403 | authentication | warning | `contact_support` |  | Your account is not active. Please contact your business owner or OgaOS support. |
| `AUTH_REQUIRED` | 401 | authentication | info | `sign_in` |  | Please sign in to continue. |
| `EMAIL_NOT_VERIFIED` | 401 | authentication | info | `none` |  | Please verify your email address. Check your inbox for the verification link. |
| `INVALID_CREDENTIALS` | 401 | authentication | warning | `fix_fields` |  | The email or password you entered is incorrect. |
| `SESSION_EXPIRED` | 401 | authentication | info | `sign_in` |  | Your session has expired. Please sign in again. |
| `VERIFICATION_CODE_EXPIRED` | 400 | authentication | info | `none` |  | This verification code has expired. Please request a new one. |
| `VERIFICATION_CODE_INVALID` | 400 | authentication | warning | `fix_fields` |  | The verification code you entered is incorrect. Please check and try again. |
| `VERIFICATION_REQUIRED` | 403 | authentication | info | `none` |  | Please complete the verification step to continue. |
| `ALREADY_PROCESSED` | 409 | conflict | info | `refresh` |  | This request has already been completed. Please refresh to see the latest information. |
| `CONFLICT` | 409 | conflict | info | `refresh` |  | This could not be completed because the record has changed. Please refresh and try again. |
| `DUPLICATE_RECORD` | 409 | conflict | info | `none` |  | This record already exists. Please check and try again. |
| `REQUEST_KEY_REUSED` | 409 | conflict | warning | `refresh` |  | This request could not be completed. Please refresh the page and try again. |
| `SERVICE_UNAVAILABLE` | 503 | database | critical | `retry` | yes | We are temporarily unable to process your request. Please try again shortly. |
| `FEATURE_NOT_IN_PLAN` | 402 | entitlement | info | `upgrade` |  | This feature is not available on your current package. |
| `PLAN_LIMIT_REACHED` | 402 | entitlement | info | `upgrade` |  | You have reached the limit for your current package. Upgrade your package to add more. |
| `SUBSCRIPTION_EXPIRED` | 402 | entitlement | info | `upgrade` |  | Your subscription has expired. Renew your package to continue using this feature. |
| `INTERNAL_ERROR` | 500 | internal | error | `retry` | yes | Something went wrong while processing your request. Please try again shortly. |
| `OUTCOME_UNKNOWN` | 503 | internal | critical | `retry` | yes | We could not confirm that this was saved. Please try again. It will not be recorded twice. |
| `TIMEOUT` | 504 | internal | error | `retry` | yes | This is taking longer than expected. Please try again shortly. |
| `INSUFFICIENT_STOCK` | 409 | inventory | info | `fix_fields` |  | There is not enough stock for this quantity. Reduce the quantity or update the stock level. |
| `OUT_OF_STOCK` | 409 | inventory | info | `none` |  | This product is currently out of stock. |
| `NETWORK_UNAVAILABLE` | n/a | network | info | `retry` | yes | Unable to connect. Please check your internet connection and try again. |
| `REQUEST_CANCELLED` | 408 | network | info | `retry` | yes | The request was interrupted. Please try again. |
| `NOT_FOUND` | 404 | not_found | info | `refresh` |  | We could not find what you were looking for. It may have been removed. |
| `BANK_ACCOUNT_UNVERIFIED` | 400 | payment | info | `fix_fields` |  | We could not verify this bank account. Please check the account number and bank, then try again. |
| `COUPON_INVALID` | 400 | payment | info | `fix_fields` |  | This coupon code is not valid or has expired. |
| `PAYMENT_FAILED` | 402 | payment | info | `none` |  | We could not complete your payment. Please check your payment details or try another method. |
| `PAYMENT_PENDING` | 409 | payment | info | `wait` |  | Your payment is being confirmed. Please wait before trying again. |
| `PAYMENT_RECEIVED_PROCESSING` | 503 | payment | critical | `wait` | yes | Your payment was received and we are finishing your request. You do not need to pay again. Please check back in a few minutes. |
| `PERMISSION_DENIED` | 403 | permission | warning | `none` |  | You do not have permission to perform this action. |
| `RATE_LIMITED` | 429 | rate_limit | warning | `wait` | yes | You are doing that too often. Please wait a moment and try again. |
| `TOO_MANY_ATTEMPTS` | 429 | rate_limit | warning | `wait` |  | Too many attempts. Please wait a few minutes and try again. |
| `PROVIDER_UNAVAILABLE` | 502 | third_party | error | `retry` | yes | One of our service partners is not responding right now. Please try again shortly. |
| `FILE_TOO_LARGE` | 413 | upload | info | `fix_fields` |  | This file is too large. Please choose a smaller file. |
| `INVALID_FILE` | 400 | upload | info | `fix_fields` |  | This file type is not supported. Please choose a different file. |
| `UPLOAD_FAILED` | 502 | upload | error | `retry` | yes | We could not upload your file. Please try again. |
| `INVALID_REQUEST` | 400 | validation | info | `fix_fields` |  | Please check the information entered and try again. |
| `REQUEST_TOO_LARGE` | 413 | validation | info | `none` |  | What you sent is too large. Please reduce its size and try again. |
| `VALIDATION_FAILED` | 400 | validation | info | `fix_fields` |  | Please check the information entered and correct the highlighted fields. |


## 4. Frontend presentation rules

| `action` / situation | UI pattern |
|---|---|
| `fix_fields` with `fields` | **Inline validation** under each field; scroll to the first. Toast only if no field is on screen. |
| `fix_fields` without `fields` | Toast with `message`. |
| `sign_in` | Clear the session, go to sign-in, show `message` there. One redirect, no toast storm. |
| `upgrade` | Upgrade prompt or modal with `message` and a "View packages" button. |
| `retry` | Toast or page error with a **Retry** button. Retrying a write must reuse the same `X-Idempotency-Key`. |
| `wait` | Informational message; offer "Check status", not "Try again". Never show this as a failure. |
| `refresh` | Toast with a **Refresh** action that reloads the record or list. |
| `contact_support` | Page-level error with the request reference. |
| Page cannot load (any 5xx on a GET) | **Page-level error state** with Retry and the reference. |
| Deleting records, cancelling invoices or sales, changing packages | **Confirmation dialog** before sending. |
| Success on a write | Short success toast with the response `message`. |

**No duplicate notifications.** Show one notification per failed action. If several requests fail together (for example, the network drops), collapse them into one toast keyed by code. The reference helper does this.

## 5. Failures halfway through an operation

The rule: **never tell a user an operation failed if it may have succeeded.**

| Situation | What happens |
|---|---|
| Sale, invoice, debt, expense, product or customer write; the response is lost (timeout, closed tab) | These routes require `X-Idempotency-Key` (`DurableWrites`). The response is stored in the **same transaction** as the write. Retrying with the same key returns the original result (`Idempotency-Replayed: true`) and records nothing twice. **The frontend must generate the key once per user action and reuse it for every retry.** |
| The database commit outcome is unknown | `OUTCOME_UNKNOWN` (503, retryable). The user sees "We could not confirm that this was saved. Please try again. It will not be recorded twice." Retry with the same key. |
| Paystack cannot be reached while verifying a subscription payment | `PAYMENT_PENDING`, never "failed". The webhook will still activate the package. |
| Paystack says the payment is still processing | `PAYMENT_PENDING`. Only `failed`, `reversed` or `abandoned` show `PAYMENT_FAILED`. |
| The payment succeeded but activating the package failed | `PAYMENT_RECEIVED_PROCESSING`: "Your payment was received… You do not need to pay again." Logged as critical, which raises an alert. |
| Network error or timeout in the browser (no response) | Treat as unknown. For writes, retry automatically once with the same key, then show `NETWORK_UNAVAILABLE` with Retry. Never show "failed to save". |
| Same request key sent with different data | `REQUEST_KEY_REUSED`. This is a frontend bug: generate a new key per user action. |

Attendance and loyalty are not in this backend yet. When they are added, include their write routes in `DurableWrites` and add success messages and catalogue entries in the same way.

## 6. Logging and monitoring

- Every log line is structured JSON (production) with `request_id`, `method`, `route` (the pattern, not the raw path), `business_id`, `user_id` / `admin_id`, `status`, `code`, `category`, `severity` and the redacted `internal_error`.
- **Never logged:** request bodies, query strings, headers, passwords, tokens or payment credentials. `usererr.Redact` masks emails (`a***@example.com`), long numbers such as phone and account numbers (`******4567`), JWTs, bearer tokens, API keys and `password=`/`otp=`/`pin=` values in any internal error text.
- Severity: `info` for user mistakes, `warning` for authentication, permission and rate-limit rejections, `error` for our faults, `critical` for database outages, unknown outcomes and payment follow-up failures.
- **Alerts** are log lines with `alert=true`:
  - every `critical` failure (at most one alert per route and code every 15 minutes);
  - any `error` or `warning` repeated 10 times within 5 minutes on the same route and code.

  Point your log platform (Fly log shipping, Better Stack, Grafana, etc.) at `alert=true` to page or email the team. To send alerts elsewhere, set `errmonitor.Default = errmonitor.New(errmonitor.Options{OnAlert: …})` at start-up.
- **Admin view:** `GET /api/v1/admin/system/errors` (super admin only) returns totals by code and category, third-party failure counts, recurring problems and the 50 most recent failures for that API instance.
- Panics are recovered, logged with a stack trace (logs only) and returned as `INTERNAL_ERROR`.
- Uncatalogued service messages are logged with `detail=uncatalogued_error_message`. Search for this regularly and add the message to `usererr/catalogue.go`.

## 7. Adding a new error

Prefer returning a typed error from services:

```go
if product.StockQuantity < qty {
    return usererr.New(usererr.CodeInsufficientStock, fmt.Errorf("product %s: have %d, want %d", product.ID, product.StockQuantity, qty))
}
return usererr.Field("due_date", "Due date must be after the invoice date.", nil)
return usererr.Provider("paystack", err) // any third-party failure
```

The cause (second argument) is for engineers and goes only to logs. The message is for business owners: plain words, no field names, and a next step where possible.

Existing `errors.New("customer not found")` and `apperr.New(...)` keep working: they are translated through the catalogue.

## 8. Testing

- `go test ./internal/pkg/usererr ./internal/pkg/errmonitor` covers the spec message table, catalogue safety (no catalogued message may read as technical), raw SQL, provider, JSON and panic text never leaking, validation-to-field mapping, PostgreSQL states, redaction and alerting.
- `go test ./internal/api/middleware -run 'Legacy|Panic|Binding|Success|PlanGate|Unknown|NonJSON|Standard|Provider'` covers the HTTP behaviour end to end with gin.
- Before release, also check manually across authentication, sales, inventory, customers, staff, invoicing, debts, online store, subscriptions, payments, feature entitlements and administration:
  1. No response body contains SQL, a stack trace, a file path, `paystack:` or a Go type name.
  2. Every 4xx has a `code`; every validation error highlights the right field.
  3. Retrying a timed-out write with the same key creates nothing twice.
  4. The log line for each failure has the request ID and enough detail to diagnose, and no personal data.
