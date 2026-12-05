# Backend verification

Validated on 19 October 2026. No production database or real customer messages were used.

- `go test ./...`: passes (integration suite skips unless its explicit test URL is set).
- `go vet ./...`: passes.
- `govulncheck ./...`: zero reachable vulnerabilities and zero vulnerabilities in imported packages; one advisory in a required module whose vulnerable code is not called.
- Isolated PostgreSQL-compatible integration: all migrations through 000023 applied, then tests exercised sales, identical-response replay, changed-payload conflict, linked debt repayment, payment replay, balance/stock consistency, overpayment rejection, required request keys, expired entitlement rejection, once-daily notification deduplication, audience deduplication, message preview/send/replay/inbox, failed-stock rollback, throttling with Retry-After, suspension, password-confirmed account closure, financial retention and empty-account deletion.
- HTML escaping and unsafe-link rejection tests; paid entitlement date/grace tests.

Integration database: PGlite with PostgreSQL wire protocol, uuid-ossp enabled. Only the old pgcrypto CREATE EXTENSION statements were omitted because this test environment provides gen_random_uuid without that extension. Native PostgreSQL migration compatibility, production-scale contention, provider delivery, Fly deployment and a penetration test were not executed. Run the integration suite against a disposable native PostgreSQL staging copy before production rollout.

This package does not certify every legacy feature or endpoint as fully audited. Existing payout scheduling and transfer completion paths retain prior implementation. Account cleanup intentionally retains shared user identities; admin deletion is restricted to business accounts without protected financial records. Review UPGRADE.md for rollout constraints.
