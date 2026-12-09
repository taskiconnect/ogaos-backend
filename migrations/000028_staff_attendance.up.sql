-- Staff attendance: one record per staff member per business per day.
-- Staff check themselves in and out; only the owner can correct a record,
-- and every correction is kept in an append-only amendment log.

CREATE TABLE attendance_settings (
  business_id   UUID PRIMARY KEY REFERENCES businesses(id) ON DELETE CASCADE,
  work_start    TIME NOT NULL DEFAULT '08:00',
  work_end      TIME NOT NULL DEFAULT '17:00',
  grace_minutes INT  NOT NULL DEFAULT 15 CHECK (grace_minutes BETWEEN 0 AND 180),
  -- ISO weekdays the business normally opens (1 = Monday ... 7 = Sunday)
  work_days     SMALLINT[] NOT NULL DEFAULT '{1,2,3,4,5,6}',
  updated_by    UUID REFERENCES users(id) ON DELETE SET NULL,
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT attendance_settings_hours CHECK (work_end > work_start),
  CONSTRAINT attendance_settings_days CHECK (work_days <@ '{1,2,3,4,5,6,7}'::smallint[])
);

CREATE TABLE attendance_records (
  id             UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  business_id    UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  user_id        UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  store_id       UUID REFERENCES stores(id) ON DELETE SET NULL,
  work_date      DATE NOT NULL,
  status         VARCHAR(12) NOT NULL CHECK (status IN ('present', 'absent', 'leave', 'off')),
  check_in_at    TIMESTAMPTZ,
  check_out_at   TIMESTAMPTZ,
  -- The rules in force when the record was made, so later changes to the
  -- business hours do not rewrite history.
  expected_start TIME NOT NULL,
  expected_end   TIME NOT NULL,
  grace_minutes  INT  NOT NULL,
  late_minutes   INT  NOT NULL DEFAULT 0 CHECK (late_minutes >= 0),
  early_minutes  INT  NOT NULL DEFAULT 0 CHECK (early_minutes >= 0),
  worked_minutes INT  NOT NULL DEFAULT 0 CHECK (worked_minutes >= 0),
  notes          TEXT,
  source         VARCHAR(8) NOT NULL DEFAULT 'self' CHECK (source IN ('self', 'owner')),
  recorded_by    UUID REFERENCES users(id) ON DELETE SET NULL,
  version        INT  NOT NULL DEFAULT 1,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT attendance_one_per_day UNIQUE (business_id, user_id, work_date),
  CONSTRAINT attendance_times CHECK (check_out_at IS NULL OR (check_in_at IS NOT NULL AND check_out_at >= check_in_at)),
  CONSTRAINT attendance_present_has_check_in CHECK ((status = 'present') = (check_in_at IS NOT NULL))
);
CREATE INDEX attendance_business_date ON attendance_records (business_id, work_date DESC);
CREATE INDEX attendance_user_date ON attendance_records (user_id, work_date DESC);

CREATE TABLE attendance_amendments (
  id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  record_id   UUID NOT NULL REFERENCES attendance_records(id) ON DELETE CASCADE,
  business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
  changed_by  UUID REFERENCES users(id) ON DELETE SET NULL,
  action      VARCHAR(8) NOT NULL CHECK (action IN ('created', 'updated')),
  reason      TEXT NOT NULL CHECK (length(btrim(reason)) >= 3),
  before      JSONB,
  after       JSONB NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX attendance_amendments_record ON attendance_amendments (record_id, created_at);

-- Amendments are append-only.
CREATE FUNCTION attendance_amendments_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND pg_trigger_depth() > 1 THEN RETURN OLD; END IF; -- cascades from businesses
  RAISE EXCEPTION 'attendance amendments cannot be changed or deleted';
END $$;
CREATE TRIGGER attendance_amendments_no_change
  BEFORE UPDATE OR DELETE ON attendance_amendments
  FOR EACH ROW EXECUTE FUNCTION attendance_amendments_append_only();

-- A record keeps its staff member, business and day for life; every change
-- must bump the version (the application checks it to stop lost updates),
-- and records are never deleted except with their business or user.
CREATE FUNCTION attendance_records_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF pg_trigger_depth() > 1 THEN RETURN OLD; END IF; -- cascades from businesses/users
    RAISE EXCEPTION 'attendance records cannot be deleted';
  END IF;
  IF NEW.business_id <> OLD.business_id OR NEW.user_id <> OLD.user_id OR NEW.work_date <> OLD.work_date THEN
    RAISE EXCEPTION 'attendance record identity cannot change';
  END IF;
  IF NEW.version <> OLD.version + 1 THEN
    RAISE EXCEPTION 'attendance record version must increase by one';
  END IF;
  NEW.updated_at := now();
  RETURN NEW;
END $$;
CREATE TRIGGER attendance_records_guard
  BEFORE UPDATE OR DELETE ON attendance_records
  FOR EACH ROW EXECUTE FUNCTION attendance_records_guard();
