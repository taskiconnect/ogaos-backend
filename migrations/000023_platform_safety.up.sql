CREATE TABLE request_results (
 scope text NOT NULL, key uuid NOT NULL, fingerprint text NOT NULL,
 status integer NOT NULL, body bytea NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(scope,key)
);
CREATE TABLE request_rate_windows (key text PRIMARY KEY, hits integer NOT NULL, expires_at timestamptz NOT NULL);
CREATE TABLE platform_messages (
 id uuid PRIMARY KEY DEFAULT uuid_generate_v4(), admin_id uuid REFERENCES platform_admins(id) ON DELETE SET NULL,
 subject varchar(160) NOT NULL, document jsonb NOT NULL, html text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE message_deliveries (
 id uuid PRIMARY KEY DEFAULT uuid_generate_v4(), message_id uuid NOT NULL REFERENCES platform_messages(id) ON DELETE CASCADE,
 user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, read_at timestamptz,
 UNIQUE(message_id,user_id)
);
CREATE INDEX message_deliveries_user ON message_deliveries(user_id,message_id);
CREATE TABLE email_outbox (
 id uuid PRIMARY KEY DEFAULT uuid_generate_v4(), dedup_key text NOT NULL UNIQUE,
 recipient text NOT NULL, subject text NOT NULL, html text NOT NULL, attachments jsonb NOT NULL DEFAULT '[]',
 status text NOT NULL DEFAULT 'pending', attempts integer NOT NULL DEFAULT 0,
 available_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX email_outbox_due ON email_outbox(available_at) WHERE status IN ('pending','processing');
CREATE TABLE platform_audit_events (id uuid PRIMARY KEY DEFAULT uuid_generate_v4(), admin_id uuid, business_id uuid, action text NOT NULL, reason text NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE daily_job_runs (day date PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now());
ALTER TABLE debts ADD COLUMN sale_id uuid REFERENCES sales(id);
CREATE UNIQUE INDEX debts_sale_id_unique ON debts(sale_id) WHERE sale_id IS NOT NULL;
WITH candidates AS (
 SELECT d.id, s.id sale_id, count(*) OVER(PARTITION BY d.id) dc, count(*) OVER(PARTITION BY s.id) sc
 FROM debts d JOIN sales s ON s.business_id=d.business_id AND s.customer_id=d.customer_id
 AND d.description='Balance from sale '||s.sale_number
 WHERE d.direction='receivable'
) UPDATE debts d SET sale_id=c.sale_id FROM candidates c WHERE d.id=c.id AND c.dc=1 AND c.sc=1;
