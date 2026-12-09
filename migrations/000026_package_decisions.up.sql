-- Package decisions made on 4 December 2026.
--   1. Public business profile is free on every package (it was listed as
--      Pro-only but never enforced). Verification and custom domain stay
--      Pro and above; verification is now enforced in the API.
--   2. Growth no longer lists 3 store branches: branches are Pro and above.
--   3. Premium stays hidden from checkout until new features are released
--      (no change needed; it was created hidden).
--   4. New features stay Premium-only (no change needed).
--   5. Paid packages get a one-day grace period before paid features stop.

INSERT INTO plan_entitlements (plan_code, feature_key, limit_value) VALUES
  ('free', 'public_profile', NULL),
  ('growth', 'public_profile', NULL)
ON CONFLICT DO NOTHING;

DELETE FROM plan_entitlements WHERE plan_code = 'growth' AND feature_key = 'limit.stores';

UPDATE plans SET grace_days = 1, updated_at = now()
 WHERE code IN ('growth', 'pro', 'premium', 'custom') AND grace_days = 0;

INSERT INTO subscription_audit_log (plan_code, actor_type, action, reason, after) VALUES
  ('free',    'system', 'plan_entitlements_replaced', 'Owner decision: public business profile is free on every package', '{"added":["public_profile"]}'),
  ('growth',  'system', 'plan_entitlements_replaced', 'Owner decision: public profile free; branches are Pro and above', '{"added":["public_profile"],"removed":["limit.stores"]}'),
  ('growth',  'system', 'plan_updated', 'Owner decision: one-day grace period for paid packages', '{"grace_days":1}'),
  ('pro',     'system', 'plan_updated', 'Owner decision: one-day grace period for paid packages', '{"grace_days":1}'),
  ('premium', 'system', 'plan_updated', 'Owner decision: one-day grace period for paid packages', '{"grace_days":1}'),
  ('custom',  'system', 'plan_updated', 'Owner decision: one-day grace period for paid packages', '{"grace_days":1}');
