# Event tickets

Migration: `000030_event_ticketing`. Feature key `event_tickets`, on the **Pro**
and **Premium** packages. It starts as **coming soon**; switch it to
*available* in Admin → Packages once released.

## Money flow (OgaOS never holds the business's money)

- When a business publishes an event with paid tickets, OgaOS registers its
  verified payout bank account with Paystack as a **subaccount**
  (`business_payout_accounts.paystack_subaccount_code`). It does the same,
  lazily, at checkout if the owner has since changed bank accounts.
- Each payment is a Paystack **split payment**: `subaccount` = the business,
  `transaction_charge` = OgaOS's **₦100 service charge** (once per payment),
  `bearer = "subaccount"` (Paystack's fee comes out of the business's share).
- **Who pays the fees is chosen per event** (`events.fee_mode`):
  - `absorb` (default): buyers pay the ticket price; the ₦100 and Paystack's
    fee come out of it. E.g. ₦5,000 → business receives about ₦4,725.
  - `pass_on`: buyers pay the ticket price plus fees, grossed up so the
    business receives its full price. E.g. ₦5,000 → buyer pays ₦5,279.19.
  - Paystack's fee is estimated as 1.5%, plus ₦100 on payments of ₦2,500 or
    more, capped at ₦2,000 (`internal/ticketrules`). Paystack settles the
    business's share to its bank, normally the next business day.
  - Each order stores `fee_mode`, `buyer_fees`, `service_charge`,
    `processing_fee` and `business_gets`.
- Free orders have no fees. Paid tickets cost at least ₦500, so the business
  always receives something after fees.

## Buying

1. `GET /api/v1/public/events/:slug` — event, business name and logo, ticket
   types with tickets left, `sales_open`.
2. `POST /api/v1/public/events/:slug/orders` `{buyer_name, buyer_email,
   buyer_phone, items:[{ticket_type_id, quantity}]}` (rate limited).
   - Holds the tickets for 30 minutes. The hold is an atomic UPDATE
     (`reserved + q <= quantity`), and a CHECK constraint backs it, so tickets
     can never be oversold.
   - Paid orders return Paystack's `authorization_url`; free orders return
     `access_token` straight away.
3. Paystack sends the buyer to `/events/:slug/tickets?reference=…`; the page
   calls `POST /api/v1/public/ticket-orders/:reference/confirm`, which verifies
   with Paystack (tickets do not wait for the webhook) and returns
   `access_token`.
4. The `charge.success` webhook (metadata `type: "event_ticket"`) also confirms
   the payment. Both paths are idempotent and check the amount and currency.
5. `GET /api/v1/public/tickets/:token` — the buyer's tickets. The page
   `/tickets/:token` shows each ticket (Style A) with download as PDF or image
   and WhatsApp share. No email is sent.

Unpaid holds are released every 5 minutes (`ExpireHolds`, run from
`cmd/api`). If a payment arrives after its hold expired, the tickets are taken
again if still available, and are issued either way because the buyer paid.

## Owner and staff (dashboard, `/api/v1/events`)

| Method | Path | Who |
|---|---|---|
| GET | `` (list), `/:id`, `/:id/orders` | owner, staff |
| POST | `` (create draft with ticket types) | owner |
| PATCH | `/:id` (edit; `status`: published, draft, cancelled) | owner |
| POST/PATCH | `/:id/ticket-types`, `/:id/ticket-types/:tid` | owner |
| POST | `/:id/check-in` `{code}` | owner, staff |

Rules:

- **Publishing** needs at least one ticket type. If any ticket is paid, a
  verified payout account is also needed; without one the owner is told to
  add it in Settings.
- **Check-in** admits each ticket once. A second scan says when the ticket
  was first used. Codes look like `OGA-7KQ4-M2XD`, from an alphabet without
  0/O/1/I/L.
- **Cancelling** an event stops sales. Refunds are handled by the business.
