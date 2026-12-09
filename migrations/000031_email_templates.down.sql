ALTER TABLE platform_messages
  DROP COLUMN IF EXISTS template_id,
  DROP COLUMN IF EXISTS audience,
  DROP COLUMN IF EXISTS button_url,
  DROP COLUMN IF EXISTS button_label,
  DROP COLUMN IF EXISTS label,
  DROP COLUMN IF EXISTS sender;
ALTER TABLE email_outbox DROP COLUMN IF EXISTS sender;
DROP TABLE IF EXISTS email_templates;
