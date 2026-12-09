-- 1. Admin messages: choose the channel(s) per message.
--    in_app: appears in the user's Messages inbox (and notification bell)
--    popup:  in-app message also opens as a pop-up the next time they open OgaOS
--    email:  sent by email
ALTER TABLE platform_messages
  ADD COLUMN in_app          boolean NOT NULL DEFAULT true,
  ADD COLUMN popup           boolean NOT NULL DEFAULT false,
  ADD COLUMN email           boolean NOT NULL DEFAULT false,
  ADD COLUMN recipient_count integer NOT NULL DEFAULT 0,
  ADD CONSTRAINT platform_messages_channel CHECK (in_app OR email),
  ADD CONSTRAINT platform_messages_popup_in_app CHECK (NOT popup OR in_app);

-- Existing messages were always in-app; record whether email went too and how many received them.
UPDATE platform_messages m SET
  email = EXISTS (SELECT 1 FROM email_outbox o WHERE o.dedup_key LIKE 'message:' || m.id::text || ':%'),
  recipient_count = (SELECT count(*) FROM message_deliveries d WHERE d.message_id = m.id);

-- 2. Weekly and monthly business summaries.
CREATE TABLE business_reports (
  id           uuid        PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id  uuid        NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  period_type  varchar(10) NOT NULL CHECK (period_type IN ('weekly', 'monthly')),
  period_start date        NOT NULL, -- first day, Africa/Lagos
  period_end   date        NOT NULL, -- last day (inclusive), Africa/Lagos
  data         jsonb       NOT NULL,
  is_final     boolean     NOT NULL DEFAULT false, -- recomputed after the period closed
  generated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (period_end >= period_start),
  UNIQUE (business_id, period_type, period_start)
);
CREATE INDEX business_reports_listing ON business_reports (business_id, period_end DESC);
CREATE INDEX business_reports_unfinal ON business_reports (period_end) WHERE NOT is_final;

-- Who has already seen the "your summary is ready" pop-up.
CREATE TABLE business_report_seen (
  report_id uuid        NOT NULL REFERENCES business_reports(id) ON DELETE CASCADE,
  user_id   uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  seen_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (report_id, user_id)
);

-- Range scans used by the summaries (and by the dashboard) per business.
CREATE INDEX IF NOT EXISTS idx_sales_business_created ON sales (business_id, created_at);
CREATE INDEX IF NOT EXISTS idx_expenses_business_date ON expenses (business_id, expense_date);
CREATE INDEX IF NOT EXISTS idx_payments_business_paid ON payments (business_id, paid_at);
CREATE INDEX IF NOT EXISTS idx_customers_business_created ON customers (business_id, created_at);

-- 3. The summaries are a feature every package includes.
INSERT INTO features (key, name, description, category, kind, status, sort_order) VALUES
  ('business_reports', 'Weekly and monthly business summaries',
   'A summary of how the business did each week and month, downloadable as PDF.', 'core', 'feature', 'available', 15)
ON CONFLICT (key) DO NOTHING;

INSERT INTO plan_entitlements (plan_code, feature_key)
SELECT code, 'business_reports' FROM plans WHERE NOT is_custom
ON CONFLICT DO NOTHING;

-- Businesses already on a Custom package get it too, so nobody misses out.
INSERT INTO business_entitlements (business_id, feature_key, enabled, note)
SELECT business_id, 'business_reports', true, 'Added with the business summaries feature'
  FROM subscriptions WHERE plan = 'custom'
ON CONFLICT (business_id, feature_key) DO NOTHING;

INSERT INTO subscription_audit_log (plan_code, actor_type, action, reason, after)
SELECT code, 'system', 'plan_entitlements_replaced', 'Business summaries added to every package', '{"added":["business_reports"]}'
  FROM plans;
