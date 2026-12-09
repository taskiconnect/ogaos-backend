DELETE FROM plan_entitlements WHERE feature_key = 'public_profile' AND plan_code IN ('free', 'growth');
INSERT INTO plan_entitlements (plan_code, feature_key, limit_value) VALUES ('growth', 'limit.stores', 3)
ON CONFLICT DO NOTHING;
UPDATE plans SET grace_days = 0, updated_at = now() WHERE code IN ('growth', 'pro', 'premium', 'custom');
-- The audit entries written by the up migration are kept (the log is append-only).
