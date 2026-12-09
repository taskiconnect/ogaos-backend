DELETE FROM business_entitlements WHERE feature_key = 'business_reports';
DELETE FROM plan_entitlements WHERE feature_key = 'business_reports';
DELETE FROM features WHERE key = 'business_reports';
DROP INDEX IF EXISTS idx_sales_business_created;
DROP INDEX IF EXISTS idx_expenses_business_date;
DROP INDEX IF EXISTS idx_payments_business_paid;
DROP INDEX IF EXISTS idx_customers_business_created;
DROP TABLE IF EXISTS business_report_seen;
DROP TABLE IF EXISTS business_reports;
ALTER TABLE platform_messages
  DROP CONSTRAINT IF EXISTS platform_messages_popup_in_app,
  DROP CONSTRAINT IF EXISTS platform_messages_channel,
  DROP COLUMN IF EXISTS recipient_count,
  DROP COLUMN IF EXISTS email,
  DROP COLUMN IF EXISTS popup,
  DROP COLUMN IF EXISTS in_app;
