-- Event ticketing. A business creates an event with ticket types and shares
-- a public link. Buyers pay with Paystack; the payment is split at the moment
-- of payment: OgaOS keeps a flat ₦100 service charge and the rest goes to the
-- business's Paystack subaccount (Paystack takes its fee from that share).
-- For each event the business chooses who pays the fees: it absorbs them
-- (buyers pay the ticket price) or passes them on (buyers pay the ticket
-- price plus the fees, so the business receives its full price). OgaOS never
-- holds the business's money. Tickets are issued as soon as payment is
-- confirmed and can be downloaded straight away.

ALTER TABLE business_payout_accounts ADD COLUMN IF NOT EXISTS paystack_subaccount_code VARCHAR(100);

CREATE TABLE events (
  id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id    UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  slug           VARCHAR(120) NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{2,119}$'),
  title          VARCHAR(160) NOT NULL CHECK (length(btrim(title)) > 0),
  description    TEXT,
  venue          VARCHAR(255) NOT NULL CHECK (length(btrim(venue)) > 0),
  starts_at      TIMESTAMPTZ NOT NULL,
  ends_at        TIMESTAMPTZ,
  sales_end_at   TIMESTAMPTZ,
  cover_image_url VARCHAR(500),
  status         VARCHAR(12) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'cancelled')),
  max_per_order  INT NOT NULL DEFAULT 10 CHECK (max_per_order BETWEEN 1 AND 50),
  fee_mode       VARCHAR(8) NOT NULL DEFAULT 'absorb' CHECK (fee_mode IN ('absorb', 'pass_on')),
  created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT events_end_after_start CHECK (ends_at IS NULL OR ends_at >= starts_at)
);
CREATE INDEX events_business ON events (business_id, starts_at DESC);

CREATE TABLE event_ticket_types (
  id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  event_id    UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  name        VARCHAR(80) NOT NULL CHECK (length(btrim(name)) > 0),
  description VARCHAR(255),
  price       BIGINT NOT NULL CHECK (price = 0 OR price >= 50000),  -- kobo; free, or at least ₦500
  quantity    INT NOT NULL CHECK (quantity BETWEEN 1 AND 100000),
  reserved    INT NOT NULL DEFAULT 0,                              -- held by unpaid orders and sold
  sort_order  INT NOT NULL DEFAULT 0,
  is_active   BOOLEAN NOT NULL DEFAULT TRUE,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  -- the database itself refuses to sell more tickets than exist
  CONSTRAINT ticket_type_capacity CHECK (reserved BETWEEN 0 AND quantity)
);
CREATE INDEX event_ticket_types_event ON event_ticket_types (event_id, sort_order);

CREATE TABLE ticket_orders (
  id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id      UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  event_id         UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  reference        VARCHAR(64) NOT NULL UNIQUE,   -- Paystack reference
  access_token     VARCHAR(64) NOT NULL UNIQUE,   -- opens the buyer's tickets
  buyer_name       VARCHAR(160) NOT NULL,
  buyer_email      VARCHAR(255),
  buyer_phone      VARCHAR(30),
  fee_mode         VARCHAR(8) NOT NULL DEFAULT 'absorb' CHECK (fee_mode IN ('absorb', 'pass_on')),
  subtotal         BIGINT NOT NULL CHECK (subtotal >= 0),         -- tickets at the business's prices, kobo
  buyer_fees       BIGINT NOT NULL DEFAULT 0 CHECK (buyer_fees >= 0), -- fees the buyer pays on top (pass_on)
  total            BIGINT NOT NULL CHECK (total = subtotal + buyer_fees), -- what the buyer pays
  service_charge   BIGINT NOT NULL CHECK (service_charge >= 0),   -- OgaOS charge, kobo
  processing_fee   BIGINT NOT NULL DEFAULT 0 CHECK (processing_fee >= 0), -- Paystack fee (estimate)
  business_gets    BIGINT NOT NULL DEFAULT 0,                     -- settled to the business (estimate)
  subaccount_code  VARCHAR(100),
  status           VARCHAR(10) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'paid', 'expired', 'cancelled')),
  released         BOOLEAN NOT NULL DEFAULT FALSE,  -- reserved tickets given back
  expires_at       TIMESTAMPTZ NOT NULL,
  paid_at          TIMESTAMPTZ,
  paystack_channel VARCHAR(30),
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ticket_orders_event ON ticket_orders (event_id, created_at DESC);
CREATE INDEX ticket_orders_pending ON ticket_orders (expires_at) WHERE status = 'pending';

CREATE TABLE ticket_order_items (
  id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  order_id       UUID NOT NULL REFERENCES ticket_orders(id) ON DELETE CASCADE,
  ticket_type_id UUID NOT NULL REFERENCES event_ticket_types(id) ON DELETE RESTRICT,
  type_name      VARCHAR(80) NOT NULL,
  unit_price     BIGINT NOT NULL CHECK (unit_price >= 0),
  quantity       INT NOT NULL CHECK (quantity BETWEEN 1 AND 50),
  CONSTRAINT ticket_order_item_once UNIQUE (order_id, ticket_type_id)
);

CREATE TABLE tickets (
  id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  order_id        UUID NOT NULL REFERENCES ticket_orders(id) ON DELETE CASCADE,
  event_id        UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  business_id     UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  ticket_type_id  UUID NOT NULL REFERENCES event_ticket_types(id) ON DELETE RESTRICT,
  code            VARCHAR(20) NOT NULL UNIQUE,     -- printed and in the QR code
  holder_name     VARCHAR(160) NOT NULL,
  seq             INT NOT NULL,                    -- "1 of 3" within the order
  status          VARCHAR(10) NOT NULL DEFAULT 'valid' CHECK (status IN ('valid', 'used', 'cancelled')),
  checked_in_at   TIMESTAMPTZ,
  checked_in_by   UUID REFERENCES users(id) ON DELETE SET NULL,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT ticket_seq_once UNIQUE (order_id, seq),
  CONSTRAINT ticket_used_has_time CHECK ((status = 'used') = (checked_in_at IS NOT NULL))
);
CREATE INDEX tickets_event ON tickets (event_id, status);

-- Ticketing is on the Pro and Premium packages. It stays "coming soon" until
-- an admin marks it available in Admin → Packages after release.
INSERT INTO features (key, name, description, category, kind, status, sort_order) VALUES
  ('event_tickets', 'Event tickets',
   'Sell event tickets online with a public link; buyers download their ticket as soon as they pay.', 'sales', 'feature', 'coming_soon', 190)
ON CONFLICT (key) DO NOTHING;

INSERT INTO plan_entitlements (plan_code, feature_key)
SELECT code, 'event_tickets' FROM plans WHERE code IN ('pro', 'premium')
ON CONFLICT DO NOTHING;

INSERT INTO subscription_audit_log (plan_code, actor_type, action, reason, after)
SELECT code, 'system', 'plan_entitlements_replaced', 'Event tickets added to Pro and Premium', '{"added":["event_tickets"]}'
  FROM plans WHERE code IN ('pro', 'premium');
