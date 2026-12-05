# Admin messaging and account API

All paths below are relative to `/api/v1`. Admin routes require an admin Bearer token with completed MFA. Messaging allows support and super_admin; account status/deletion requires super_admin and fresh password confirmation. User inbox routes require a user Bearer token. Responses use `{ "data": ... }` or `{ "message": ... }`.

## Compose and send

1. GET `/admin/messages/recipients?q=<name-or-email>` — up to 50 matching active users. Keep selected IDs across searches.
2. POST `/admin/messages/preview` — send the payload below with a new `X-Idempotency-Key` UUID. The response contains `count` and `confirmation`.
3. Show the subject, formatted message and count for confirmation.
4. POST `/admin/messages` — identical payload plus returned `confirmation`, with a new action UUID. Reuse this UUID and identical payload after uncertain failures.

```json
{
  "subject": "An update from OgaOS",
  "document": [
    {"kind":"heading","runs":[{"text":"Welcome","bold":true}]},
    {"kind":"paragraph","runs":[{"text":"Your business dashboard is available.","italic":true,"underline":true}]},
    {"kind":"bullet","runs":[{"text":"Visit your dashboard","link":"https://example.com/dashboard"}]}
  ],
  "user_ids": ["USER_UUID"],
  "all": false,
  "email": true
}
```

Block kinds: paragraph, heading, quote, bullet. Run marks: bold, italic, underline, strike, optional HTTPS link. Only structured documents are accepted; arbitrary HTML and CSS are not accepted. Up to 100 blocks/50,000 text bytes. Selected audiences support 1–1,000 IDs; `all=true` targets all active users up to a safety cap of 10,000. Duplicate recipient IDs are removed. An audience/content change invalidates the confirmation.

GET `/admin/messages` returns the latest 100 sent messages with recipient/read counts. GET `/messages` returns the signed-in user's latest 100 inbox messages; PATCH `/messages/:id/read` marks that user's copy read. SMS and WhatsApp are disabled; POST `/debts/:id/reminder` returns 503.

## Account controls

GET `/admin/businesses/:id/deletion-preview` returns the account name, status, protected record counts and `can_delete`.

PATCH `/admin/businesses/:id/status` accepts `{"status":"active|suspended|closed","password":"CURRENT_ADMIN_PASSWORD","reason":"Reason of 10–1000 characters"}`.

DELETE `/admin/businesses/:id` accepts a JSON body with `password`, `reason`, and `name` matching the exact business name. The account must already be closed and have no protected financial records. The transaction checks this again before deletion and writes an audit event. Related records may still prevent deletion. No shared user identity is deleted.

Do not log passwords or include them in audit events. Proxy DELETE requests with their JSON body. Keep the admin confirmation password only in component memory, and clear it after use.
