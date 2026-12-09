-- Phase 4: central subscription and feature-entitlement system.
--
-- Packages are data, not code. A package (plan) grants features and limits;
-- a business may additionally have per-business entitlements, which is how
-- Custom packages are built and how an admin suspends a single feature.
--
-- This migration changes nobody's access: Free, Growth and Pro are seeded with
-- exactly the features and limits the code enforced before, and businesses on
-- the old "custom" plan (which meant "everything") get every feature granted
-- individually. The new Premium package is created hidden from checkout.

-- ── Catalogue of features and limits ──────────────────────────────────────────
CREATE TABLE features (
  key                 varchar(64)  PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_.]*$'),
  name                varchar(120) NOT NULL,
  description         text         NOT NULL DEFAULT '',
  category            varchar(40)  NOT NULL DEFAULT 'general',
  kind                varchar(10)  NOT NULL CHECK (kind IN ('feature', 'limit')),
  -- coming_soon: can be put in packages now, becomes usable when released.
  status              varchar(20)  NOT NULL DEFAULT 'available'
                      CHECK (status IN ('available', 'coming_soon', 'retired')),
  -- Suggested monthly price (kobo) when sold inside a Custom package.
  addon_monthly_price bigint       CHECK (addon_monthly_price IS NULL OR addon_monthly_price >= 0),
  sort_order          integer      NOT NULL DEFAULT 0,
  created_at          timestamptz  NOT NULL DEFAULT now(),
  updated_at          timestamptz  NOT NULL DEFAULT now()
);

CREATE TABLE plans (
  code          varchar(20)  PRIMARY KEY CHECK (code ~ '^[a-z][a-z0-9_]*$'),
  name          varchar(60)  NOT NULL,
  description   text         NOT NULL DEFAULT '',
  monthly_price bigint       NOT NULL DEFAULT 0 CHECK (monthly_price >= 0), -- kobo
  is_public     boolean      NOT NULL DEFAULT true,  -- offered at checkout
  is_custom     boolean      NOT NULL DEFAULT false, -- configured per business
  grace_days    integer      NOT NULL DEFAULT 0 CHECK (grace_days BETWEEN 0 AND 30),
  sort_order    integer      NOT NULL DEFAULT 0,
  created_at    timestamptz  NOT NULL DEFAULT now(),
  updated_at    timestamptz  NOT NULL DEFAULT now()
);

-- A row means the plan includes the feature. For limits, limit_value is the
-- maximum (-1 = unlimited).
CREATE TABLE plan_entitlements (
  plan_code   varchar(20) NOT NULL REFERENCES plans(code) ON UPDATE CASCADE ON DELETE CASCADE,
  feature_key varchar(64) NOT NULL REFERENCES features(key) ON UPDATE CASCADE ON DELETE CASCADE,
  limit_value integer CHECK (limit_value IS NULL OR limit_value >= -1),
  PRIMARY KEY (plan_code, feature_key)
);

-- Per-business entitlements.
--   enabled   = true → granted (Custom packages, or an extra on a standard plan)
--   suspended = true → switched off for this business, whatever the package says
CREATE TABLE business_entitlements (
  business_id   uuid        NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  feature_key   varchar(64) NOT NULL REFERENCES features(key) ON UPDATE CASCADE ON DELETE RESTRICT,
  enabled       boolean     NOT NULL DEFAULT false,
  suspended     boolean     NOT NULL DEFAULT false,
  CHECK (enabled OR suspended), -- a row that does nothing is not stored
  limit_value   integer     CHECK (limit_value IS NULL OR limit_value >= -1),
  monthly_price bigint      CHECK (monthly_price IS NULL OR monthly_price >= 0), -- kobo, Custom pricing
  note          text        NOT NULL DEFAULT '',
  updated_by    uuid        REFERENCES platform_admins(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (business_id, feature_key)
);

-- Append-only history of every subscription and package change. No foreign
-- key on business_id so the history survives an account deletion.
CREATE TABLE subscription_audit_log (
  id          uuid        PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id uuid,
  plan_code   varchar(20),
  actor_type  varchar(10) NOT NULL CHECK (actor_type IN ('admin', 'system', 'business')),
  actor_id    uuid,
  action      varchar(60) NOT NULL,
  reason      text        NOT NULL DEFAULT '',
  before      jsonb,
  after       jsonb,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX subscription_audit_business ON subscription_audit_log (business_id, created_at DESC) WHERE business_id IS NOT NULL;
CREATE INDEX subscription_audit_plan ON subscription_audit_log (plan_code, created_at DESC) WHERE plan_code IS NOT NULL;

CREATE FUNCTION subscription_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'subscription_audit_log is append-only';
END $$;
CREATE TRIGGER subscription_audit_no_change
  BEFORE UPDATE OR DELETE ON subscription_audit_log
  FOR EACH ROW EXECUTE FUNCTION subscription_audit_append_only();

-- ── Seed: features (keys match what the API already checks) ───────────────────
INSERT INTO features (key, name, description, category, kind, status, sort_order) VALUES
 ('dashboard',        'Business dashboard',            'Overview of sales, balances and activity.',                  'core',       'feature', 'available',   10),
 ('digital_store',    'Digital store',                 'Sell digital products with online checkout.',                'selling',    'feature', 'available',   20),
 ('sales',            'Sales recording',               'Record sales, receipts and part payments.',                  'selling',    'feature', 'available',   30),
 ('products',         'Products and inventory',        'Product catalogue and stock levels.',                        'selling',    'feature', 'available',   40),
 ('customers_basic',  'Customer management',           'Customer records and history.',                              'customers',  'feature', 'available',   50),
 ('invoices',         'Invoicing',                     'Create, send and track invoices.',                           'finance',    'feature', 'available',   60),
 ('debt_tracking',    'Debt management',               'Track money owed to and by the business.',                   'finance',    'feature', 'available',   70),
 ('ledger',           'Ledger',                        'Running record of money in and out.',                        'finance',    'feature', 'available',   80),
 ('expense_tracking', 'Expense tracking',              'Record and summarise business expenses.',                    'finance',    'feature', 'available',   90),
 ('staff_management', 'Staff management',              'Add staff accounts with their own sign-in.',                 'team',       'feature', 'available',  100),
 ('stores',           'Multiple store branches',       'Run more than one branch.',                                  'team',       'feature', 'available',  110),
 ('recruitment',      'Recruitment',                   'Post jobs and review applications.',                         'team',       'feature', 'available',  120),
 ('public_profile',   'Public business profile',       'Business page in the OgaOS directory.',                      'presence',   'feature', 'available',  130),
 ('identity_kyc',     'Business identity verification','Verified business badge.',                                  'presence',   'feature', 'available',  140),
 ('custom_domain',    'Custom domain',                 'Use your own web address.',                                  'presence',   'feature', 'available',  150),
 ('priority_support', 'Priority support',              'Faster responses from OgaOS support.',                       'support',    'feature', 'available',  160),
 -- New features (Phase 2 and earlier decisions). Usable once released.
 ('attendance',       'Staff attendance',              'Staff check-in, check-out, lateness and hours.',             'team',       'feature', 'coming_soon', 170),
 ('recurring_fees',   'Monthly customer fees',         'Recurring customer bills, payment tracking and reminders.',  'finance',    'feature', 'coming_soon', 180),
 ('payroll',          'Business wallet and payroll',   'Fund a wallet and pay staff automatically.',                 'finance',    'feature', 'coming_soon', 190),
 ('loyalty',          'Customer loyalty programme',    'Reward returning customers.',                                'customers',  'feature', 'coming_soon', 200),
 ('whatsapp',         'WhatsApp Business integration', 'Send receipts, invoices and reminders on WhatsApp.',         'customers',  'feature', 'coming_soon', 210),
 ('online_store',     'Mini online store',             'Online catalogue and ordering for physical products.',      'selling',    'feature', 'coming_soon', 220),
 -- Limits (-1 = unlimited)
 ('limit.staff',              'Staff accounts',             'Active staff accounts.',                              'limits', 'limit', 'available', 900),
 ('limit.stores',             'Store branches',             'Branches, including the main store.',                 'limits', 'limit', 'available', 910),
 ('limit.products',           'Products',                   'Active products.',                                    'limits', 'limit', 'available', 920),
 ('limit.customers',          'Customers',                  'Active customer records.',                            'limits', 'limit', 'available', 930),
 ('limit.sales_per_month',    'Sales per month',            'Sales recorded per calendar month.',                  'limits', 'limit', 'available', 940),
 ('limit.products_per_month', 'New products per month',     'Products added per calendar month.',                  'limits', 'limit', 'available', 950);

-- ── Seed: plans (prices in kobo, unchanged for existing packages) ─────────────
INSERT INTO plans (code, name, description, monthly_price, is_public, is_custom, grace_days, sort_order) VALUES
 ('free',    'Free',    'For businesses starting out with basic tools and limited monthly usage.', 0,      false, false, 0, 10),
 ('growth',  'Growth',  'Day-to-day tools for growing businesses.',                                  185000, true,  false, 0, 20),
 ('pro',     'Pro',     'Branches, recruitment and advanced tools.',                                 450000, true,  false, 0, 30),
 -- Hidden from checkout until the first new feature is released.
 ('premium', 'Premium', 'The complete OgaOS experience, including every new feature.',               650000, false, false, 0, 40),
 ('custom',  'Custom',  'Only the features a business needs, at an agreed price.',                   0,      false, true,  0, 50);

-- Free: exactly what was enforced before (5 sales and 5 new products a month).
INSERT INTO plan_entitlements (plan_code, feature_key, limit_value) VALUES
 ('free', 'dashboard', NULL), ('free', 'digital_store', NULL), ('free', 'sales', NULL), ('free', 'products', NULL),
 ('free', 'limit.staff', 0), ('free', 'limit.stores', 1), ('free', 'limit.products', -1), ('free', 'limit.customers', 0),
 ('free', 'limit.sales_per_month', 5), ('free', 'limit.products_per_month', 5);

INSERT INTO plan_entitlements (plan_code, feature_key, limit_value) VALUES
 ('growth', 'dashboard', NULL), ('growth', 'digital_store', NULL), ('growth', 'sales', NULL), ('growth', 'products', NULL),
 ('growth', 'ledger', NULL), ('growth', 'invoices', NULL), ('growth', 'debt_tracking', NULL),
 ('growth', 'customers_basic', NULL), ('growth', 'staff_management', NULL),
 ('growth', 'limit.staff', 5), ('growth', 'limit.stores', 3), ('growth', 'limit.products', 100), ('growth', 'limit.customers', 500);

INSERT INTO plan_entitlements (plan_code, feature_key, limit_value)
SELECT 'pro', feature_key, limit_value FROM plan_entitlements
 WHERE plan_code = 'growth' AND feature_key NOT LIKE 'limit.%';
INSERT INTO plan_entitlements (plan_code, feature_key, limit_value) VALUES
 ('pro', 'recruitment', NULL), ('pro', 'stores', NULL), ('pro', 'identity_kyc', NULL), ('pro', 'public_profile', NULL),
 ('pro', 'expense_tracking', NULL), ('pro', 'custom_domain', NULL), ('pro', 'priority_support', NULL),
 ('pro', 'limit.staff', 10), ('pro', 'limit.stores', -1), ('pro', 'limit.products', -1), ('pro', 'limit.customers', -1);

-- Premium: every feature, including those not yet released, and no limits
-- other than the monthly caps that only apply to Free.
INSERT INTO plan_entitlements (plan_code, feature_key, limit_value)
SELECT 'premium', key, CASE WHEN kind = 'limit' THEN -1 END
  FROM features
 WHERE key NOT IN ('limit.sales_per_month', 'limit.products_per_month');

-- ── Existing subscriptions ────────────────────────────────────────────────────
-- Refuse to guess: stop if any subscription has a plan we do not know.
DO $$
DECLARE unknown text;
BEGIN
  SELECT string_agg(DISTINCT plan, ', ') INTO unknown
    FROM subscriptions WHERE plan NOT IN (SELECT code FROM plans);
  IF unknown IS NOT NULL THEN
    RAISE EXCEPTION 'Subscriptions use unknown plan(s): %. Map them to a plan before running this migration.', unknown;
  END IF;
END $$;

ALTER TABLE subscriptions
  ADD COLUMN custom_monthly_price  bigint  CHECK (custom_monthly_price IS NULL OR custom_monthly_price >= 0),
  ADD COLUMN billing_period_months integer NOT NULL DEFAULT 1 CHECK (billing_period_months BETWEEN 1 AND 24),
  ADD CONSTRAINT subscriptions_plan_fkey FOREIGN KEY (plan) REFERENCES plans(code) ON UPDATE CASCADE;

-- The old "custom" plan meant "everything, unlimited". Keep that exactly by
-- granting each current feature and an unlimited value for each limit.
INSERT INTO business_entitlements (business_id, feature_key, enabled, limit_value, note)
SELECT s.business_id, f.key, true,
       CASE WHEN f.kind = 'limit' THEN -1 END,
       'Migrated: the previous Custom plan included every feature'
  FROM subscriptions s
 CROSS JOIN features f
 WHERE s.plan = 'custom'
   AND f.status = 'available'
   AND f.key NOT IN ('limit.sales_per_month', 'limit.products_per_month')
ON CONFLICT DO NOTHING;

INSERT INTO subscription_audit_log (business_id, plan_code, actor_type, action, reason, after)
SELECT s.business_id, s.plan, 'system', 'migrated_to_entitlements',
       'Feature entitlement system introduced; access unchanged',
       jsonb_build_object('plan', s.plan, 'status', s.status, 'current_period_end', s.current_period_end)
  FROM subscriptions s
 WHERE s.plan <> 'free';

-- Every guarded request reads one subscription row and the business's
-- entitlement rows; both are served by their primary/unique keys
-- (subscriptions.business_id, business_entitlements PK), so no new index is needed.
