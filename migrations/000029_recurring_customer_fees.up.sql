-- Monthly customer fees. An agreement says what a customer pays each month;
-- OgaOS creates one bill per agreement per month, so paying November never
-- marks December as paid. Payments are append-only; a mistake is corrected
-- with a reversal, which keeps the history.

CREATE TABLE fee_agreements (
  id                 UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id        UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  customer_id        UUID NOT NULL REFERENCES customers(id) ON DELETE RESTRICT,
  service_name       VARCHAR(160) NOT NULL CHECK (length(btrim(service_name)) > 0),
  amount             BIGINT NOT NULL CHECK (amount > 0),              -- kobo per month
  due_day            SMALLINT NOT NULL CHECK (due_day BETWEEN 1 AND 31), -- clamped to short months
  start_month        DATE NOT NULL CHECK (extract(day FROM start_month) = 1),
  end_month          DATE CHECK (end_month IS NULL OR (extract(day FROM end_month) = 1 AND end_month >= start_month)),
  status             VARCHAR(10) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'cancelled')),
  remind_owner       BOOLEAN NOT NULL DEFAULT TRUE,
  remind_days_before SMALLINT NOT NULL DEFAULT 3 CHECK (remind_days_before BETWEEN 0 AND 15),
  remind_customer    BOOLEAN NOT NULL DEFAULT FALSE,
  notes              TEXT,
  created_by         UUID REFERENCES users(id) ON DELETE SET NULL,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  cancelled_at       TIMESTAMPTZ
);
CREATE INDEX fee_agreements_business ON fee_agreements (business_id, status);
CREATE INDEX fee_agreements_customer ON fee_agreements (customer_id);

CREATE TABLE fee_bills (
  id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id      UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  agreement_id     UUID NOT NULL REFERENCES fee_agreements(id) ON DELETE CASCADE,
  customer_id      UUID NOT NULL REFERENCES customers(id) ON DELETE RESTRICT,
  period           DATE NOT NULL CHECK (extract(day FROM period) = 1),
  due_date         DATE NOT NULL,
  amount           BIGINT NOT NULL CHECK (amount > 0),
  amount_paid      BIGINT NOT NULL DEFAULT 0,
  status           VARCHAR(10) NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'part_paid', 'paid')),
  last_reminded_on DATE,
  reminders_sent   INT NOT NULL DEFAULT 0,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT fee_bill_one_per_month UNIQUE (agreement_id, period),
  CONSTRAINT fee_bill_paid_range CHECK (amount_paid BETWEEN 0 AND amount)
);
CREATE INDEX fee_bills_business_period ON fee_bills (business_id, period DESC);
CREATE INDEX fee_bills_unpaid ON fee_bills (due_date) WHERE status <> 'paid';

CREATE TABLE fee_payments (
  id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  bill_id     UUID NOT NULL REFERENCES fee_bills(id) ON DELETE CASCADE,
  amount      BIGINT NOT NULL CHECK (amount <> 0),  -- kobo; negative = reversal
  method      VARCHAR(12) NOT NULL CHECK (method IN ('cash', 'transfer', 'pos', 'card', 'other')),
  reference   VARCHAR(120),
  paid_on     DATE NOT NULL,
  note        TEXT,
  reverses_id UUID UNIQUE REFERENCES fee_payments(id),  -- each payment can be reversed once
  recorded_by UUID REFERENCES users(id) ON DELETE SET NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT fee_payment_reversal CHECK ((amount < 0) = (reverses_id IS NOT NULL))
);
CREATE INDEX fee_payments_bill ON fee_payments (bill_id, created_at);

-- Payments keep the bill's paid amount and status in step. The CHECK on
-- fee_bills rejects a payment above the outstanding amount.
CREATE FUNCTION fee_payments_apply() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE fee_bills
     SET amount_paid = amount_paid + NEW.amount,
         status = CASE WHEN amount_paid + NEW.amount >= amount THEN 'paid'
                       WHEN amount_paid + NEW.amount > 0 THEN 'part_paid'
                       ELSE 'open' END,
         updated_at = now()
   WHERE id = NEW.bill_id;
  RETURN NEW;
END $$;
CREATE TRIGGER fee_payments_apply AFTER INSERT ON fee_payments
  FOR EACH ROW EXECUTE FUNCTION fee_payments_apply();

CREATE FUNCTION fee_payments_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND pg_trigger_depth() > 1 THEN RETURN OLD; END IF; -- cascades
  RAISE EXCEPTION 'fee payments cannot be changed or deleted; record a reversal instead';
END $$;
CREATE TRIGGER fee_payments_no_change BEFORE UPDATE OR DELETE ON fee_payments
  FOR EACH ROW EXECUTE FUNCTION fee_payments_append_only();
