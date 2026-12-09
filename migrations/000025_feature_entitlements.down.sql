-- Reverting keeps subscriptions on the same plan codes. Custom-package
-- configuration and the change history are lost, so export them first.
ALTER TABLE subscriptions
  DROP CONSTRAINT IF EXISTS subscriptions_plan_fkey,
  DROP COLUMN IF EXISTS custom_monthly_price,
  DROP COLUMN IF EXISTS billing_period_months;

-- The old code does not know the premium plan.
UPDATE subscriptions SET plan = 'pro' WHERE plan = 'premium';

DROP TRIGGER IF EXISTS subscription_audit_no_change ON subscription_audit_log;
DROP FUNCTION IF EXISTS subscription_audit_append_only();
DROP TABLE IF EXISTS subscription_audit_log;
DROP TABLE IF EXISTS business_entitlements;
DROP TABLE IF EXISTS plan_entitlements;
DROP TABLE IF EXISTS plans;
DROP TABLE IF EXISTS features;
