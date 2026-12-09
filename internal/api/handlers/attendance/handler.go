// Package attendance serves staff check-in/check-out and the owner's
// attendance register. Staff can only check themselves in and out; only the
// owner can add or correct records, and each correction needs a reason and
// is kept in an append-only amendment log.
package attendance

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/api/response"
	att "ogaos-backend/internal/attendance"
	"ogaos-backend/internal/pkg/requestdb"
	"ogaos-backend/internal/pkg/usererr"
)

type Handler struct{ db *gorm.DB }

func NewHandler(db *gorm.DB) *Handler { return &Handler{db: db} }

// Record is an attendance record as the API returns it.
type Record struct {
	ID            uuid.UUID  `json:"id"`
	UserID        uuid.UUID  `json:"user_id"`
	StaffName     string     `json:"staff_name"`
	StoreID       *uuid.UUID `json:"store_id"`
	StoreName     *string    `json:"store_name"`
	WorkDate      string     `json:"work_date"`
	Status        string     `json:"status"`
	CheckInAt     *time.Time `json:"check_in_at"`
	CheckOutAt    *time.Time `json:"check_out_at"`
	ExpectedStart string     `json:"expected_start"`
	ExpectedEnd   string     `json:"expected_end"`
	GraceMinutes  int        `json:"grace_minutes"`
	LateMinutes   int        `json:"late_minutes"`
	EarlyMinutes  int        `json:"early_minutes"`
	WorkedMinutes int        `json:"worked_minutes"`
	Late          bool       `json:"late"`
	LeftEarly     bool       `json:"left_early"`
	Notes         *string    `json:"notes"`
	Source        string     `json:"source"`
	Amended       bool       `json:"amended"`
	Version       int        `json:"version"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const recordSelect = `
	r.id, r.user_id, trim(u.first_name || ' ' || u.last_name) AS staff_name, r.store_id, s.name AS store_name,
	r.work_date::text AS work_date, r.status, r.check_in_at, r.check_out_at,
	to_char(r.expected_start, 'HH24:MI') AS expected_start, to_char(r.expected_end, 'HH24:MI') AS expected_end,
	r.grace_minutes, r.late_minutes, r.early_minutes, r.worked_minutes, r.notes, r.source, r.version,
	EXISTS (SELECT 1 FROM attendance_amendments a WHERE a.record_id = r.id AND a.action = 'updated') AS amended,
	r.created_at, r.updated_at`

const recordFrom = `attendance_records r JOIN users u ON u.id = r.user_id LEFT JOIN stores s ON s.id = r.store_id`

func finish(rs []Record) []Record {
	for i := range rs {
		rs[i].Late = rs[i].LateMinutes > 0
		rs[i].LeftEarly = rs[i].EarlyMinutes > 0
	}
	return rs
}

func ids(c *gin.Context) (business, user uuid.UUID, owner bool) {
	b, _ := c.Get(middleware.ContextKeyBusinessID)
	u, _ := c.Get(middleware.ContextKeyUserID)
	r, _ := c.Get(middleware.ContextKeyRole)
	business, _ = b.(uuid.UUID)
	user, _ = u.(uuid.UUID)
	owner = r == middleware.RoleOwner
	return
}

func (h *Handler) tx(c *gin.Context) *gorm.DB { return requestdb.Get(c, h.db) }

func fail(c *gin.Context, err error) {
	response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
}

func (h *Handler) one(db *gorm.DB, bid, id uuid.UUID) (*Record, error) {
	var rs []Record
	if err := db.Table(recordFrom).Select(recordSelect).Where("r.business_id = ? AND r.id = ?", bid, id).Scan(&rs).Error; err != nil {
		return nil, err
	}
	if len(rs) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &finish(rs)[0], nil
}

// ── Settings ──────────────────────────────────────────────────────────────

type Settings struct {
	WorkStart    string  `json:"work_start"`
	WorkEnd      string  `json:"work_end"`
	GraceMinutes int     `json:"grace_minutes"`
	WorkDays     []int16 `json:"work_days"`
}

func loadSettings(db *gorm.DB, bid uuid.UUID) (Settings, att.Rules, error) {
	var row struct {
		WorkStart    string
		WorkEnd      string
		GraceMinutes int
		WorkDays     string
	}
	err := db.Raw(`SELECT to_char(work_start,'HH24:MI') AS work_start, to_char(work_end,'HH24:MI') AS work_end,
	                      grace_minutes, work_days::text AS work_days
	                 FROM attendance_settings WHERE business_id = ?`, bid).Scan(&row).Error
	if err != nil {
		return Settings{}, att.Rules{}, err
	}
	if row.WorkStart == "" {
		r := att.DefaultRules
		return Settings{r.Start.String(), r.End.String(), r.GraceMinutes, []int16{1, 2, 3, 4, 5, 6}}, r, nil
	}
	s := Settings{WorkStart: row.WorkStart, WorkEnd: row.WorkEnd, GraceMinutes: row.GraceMinutes, WorkDays: parseDays(row.WorkDays)}
	start, _ := att.ParseClock(s.WorkStart)
	end, _ := att.ParseClock(s.WorkEnd)
	return s, att.Rules{Start: start, End: end, GraceMinutes: s.GraceMinutes}, nil
}

func parseDays(pg string) []int16 {
	out := []int16{}
	for _, p := range strings.Split(strings.Trim(pg, "{}"), ",") {
		var d int16
		if _, err := fmt.Sscan(p, &d); err == nil {
			out = append(out, d)
		}
	}
	return out
}

// GET /attendance/settings
func (h *Handler) GetSettings(c *gin.Context) {
	bid, _, _ := ids(c)
	s, _, err := loadSettings(h.tx(c), bid)
	if err != nil {
		fail(c, err)
		return
	}
	response.OK(c, s)
}

// PUT /attendance/settings (owner)
func (h *Handler) PutSettings(c *gin.Context) {
	bid, uid, _ := ids(c)
	var in Settings
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	start, err1 := att.ParseClock(in.WorkStart)
	end, err2 := att.ParseClock(in.WorkEnd)
	switch {
	case err1 != nil:
		response.Err(c, usererr.Field("work_start", "Enter the opening time as HH:MM.", err1))
		return
	case err2 != nil:
		response.Err(c, usererr.Field("work_end", "Enter the closing time as HH:MM.", err2))
		return
	case end <= start:
		response.Err(c, usererr.Field("work_end", "Closing time must be after opening time.", nil))
		return
	case in.GraceMinutes < 0 || in.GraceMinutes > 180:
		response.Err(c, usererr.Field("grace_minutes", "Grace period must be between 0 and 180 minutes.", nil))
		return
	}
	days := map[int16]bool{}
	for _, d := range in.WorkDays {
		if d < 1 || d > 7 {
			response.Err(c, usererr.Field("work_days", "Choose working days from Monday to Sunday.", nil))
			return
		}
		days[d] = true
	}
	if len(days) == 0 {
		response.Err(c, usererr.Field("work_days", "Choose at least one working day.", nil))
		return
	}
	list := make([]string, 0, len(days))
	for d := int16(1); d <= 7; d++ {
		if days[d] {
			list = append(list, fmt.Sprint(d))
		}
	}
	err := h.tx(c).Exec(`
		INSERT INTO attendance_settings (business_id, work_start, work_end, grace_minutes, work_days, updated_by, updated_at)
		VALUES (?, ?::time, ?::time, ?, ?::smallint[], ?, now())
		ON CONFLICT (business_id) DO UPDATE SET work_start = EXCLUDED.work_start, work_end = EXCLUDED.work_end,
		       grace_minutes = EXCLUDED.grace_minutes, work_days = EXCLUDED.work_days,
		       updated_by = EXCLUDED.updated_by, updated_at = now()`,
		bid, start.String(), end.String(), in.GraceMinutes, "{"+strings.Join(list, ",")+"}", uid).Error
	if err != nil {
		fail(c, err)
		return
	}
	s, _, _ := loadSettings(h.tx(c), bid)
	response.Success(c, 200, "Working hours saved. They apply to new attendance records.", s)
}

// ── Today ─────────────────────────────────────────────────────────────────

type TeamMember struct {
	UserID uuid.UUID `json:"user_id"`
	Name   string    `json:"name"`
	Role   string    `json:"role"`
	Record *Record   `json:"record" gorm:"-"` // filled in after the query
}

// GET /attendance/today — the caller's own record, and for the owner the
// whole team for today.
func (h *Handler) Today(c *gin.Context) {
	bid, uid, owner := ids(c)
	db := h.tx(c)
	now := time.Now()
	date := att.WorkDate(now)
	settings, _, err := loadSettings(db, bid)
	if err != nil {
		fail(c, err)
		return
	}
	var recs []Record
	q := db.Table(recordFrom).Select(recordSelect).Where("r.business_id = ? AND r.work_date = ?", bid, date)
	if !owner {
		q = q.Where("r.user_id = ?", uid)
	}
	if err := q.Scan(&recs).Error; err != nil {
		fail(c, err)
		return
	}
	finish(recs)
	byUser := map[uuid.UUID]*Record{}
	for i := range recs {
		byUser[recs[i].UserID] = &recs[i]
	}
	// An open record from yesterday (checked in before midnight, not yet out).
	var open []Record
	if err := db.Table(recordFrom).Select(recordSelect).
		Where("r.business_id = ? AND r.user_id = ? AND r.check_out_at IS NULL AND r.check_in_at > ?", bid, uid, now.Add(-24*time.Hour)).
		Order("r.check_in_at DESC").Limit(1).Scan(&open).Error; err != nil {
		fail(c, err)
		return
	}
	mine := byUser[uid]
	if mine == nil && len(open) > 0 {
		mine = &finish(open)[0]
	}
	weekday := int16(now.In(att.Lagos).Weekday())
	if weekday == 0 {
		weekday = 7
	}
	workDay := false
	for _, d := range settings.WorkDays {
		workDay = workDay || d == weekday
	}
	out := gin.H{"date": date, "work_day": workDay, "settings": settings, "mine": mine}
	if owner {
		var members []TeamMember
		if err := db.Raw(`
			SELECT bu.user_id, trim(u.first_name || ' ' || u.last_name) AS name, bu.role
			  FROM business_users bu JOIN users u ON u.id = bu.user_id
			 WHERE bu.business_id = ? AND bu.is_active AND u.is_active
			 ORDER BY (bu.role = 'owner') DESC, u.first_name, u.last_name`, bid).Scan(&members).Error; err != nil {
			fail(c, err)
			return
		}
		for i := range members {
			members[i].Record = byUser[members[i].UserID]
		}
		out["team"] = members
	}
	response.OK(c, out)
}

// ── Self check-in / check-out ─────────────────────────────────────────────

type checkInput struct {
	StoreID *uuid.UUID `json:"store_id"`
	Notes   string     `json:"notes" binding:"max=500"`
}

func nullable(s string) *string {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

// POST /attendance/check-in
func (h *Handler) CheckIn(c *gin.Context) {
	bid, uid, _ := ids(c)
	var in checkInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	db := h.tx(c)
	now := time.Now()
	date := att.WorkDate(now)
	_, rules, err := loadSettings(db, bid)
	if err != nil {
		fail(c, err)
		return
	}
	f := att.Compute(date, rules, now, nil)
	// gorm cannot scan a single UUID column into a bare uuid.UUID (it is an
	// array type), so the new ID is read through a struct.
	var ret struct{ ID uuid.UUID }
	err = db.Raw(`
		INSERT INTO attendance_records (business_id, user_id, store_id, work_date, status, check_in_at,
		       expected_start, expected_end, grace_minutes, late_minutes, notes, source, recorded_by)
		VALUES (?, ?, ?, ?::date, 'present', ?, ?::time, ?::time, ?, ?, ?, 'self', ?)
		ON CONFLICT ON CONSTRAINT attendance_one_per_day DO NOTHING
		RETURNING id`,
		bid, uid, in.StoreID, date, now.UTC(), rules.Start.String(), rules.End.String(), rules.GraceMinutes,
		f.LateMinutes, nullable(in.Notes), uid).Scan(&ret).Error
	if err != nil {
		fail(c, err)
		return
	}
	id := ret.ID
	if id == uuid.Nil { // already a record for today: report it rather than fail
		var existing []Record
		if err := db.Table(recordFrom).Select(recordSelect).
			Where("r.business_id = ? AND r.user_id = ? AND r.work_date = ?", bid, uid, date).Scan(&existing).Error; err != nil || len(existing) == 0 {
			fail(c, errors.Join(err, errors.New("attendance record vanished")))
			return
		}
		r := finish(existing)[0]
		if r.Status != "present" {
			response.Err(c, usererr.WithMessage(usererr.CodeConflict,
				fmt.Sprintf("Today is recorded as %s for you. Ask the business owner to change it.", r.Status), nil))
			return
		}
		response.Success(c, 200, "You are already checked in for today.", r)
		return
	}
	r, err := h.one(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	msg := "Checked in. Have a good day!"
	if r.Late {
		msg = fmt.Sprintf("Checked in, %d minutes after opening time.", r.LateMinutes)
	}
	response.Success(c, 201, msg, r)
}

// POST /attendance/check-out
func (h *Handler) CheckOut(c *gin.Context) {
	bid, uid, _ := ids(c)
	var in checkInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	db := h.tx(c)
	now := time.Now()
	var rec struct {
		ID           uuid.UUID
		WorkDate     string
		CheckInAt    time.Time
		CheckOutAt   *time.Time
		ExpectedEnd  string
		Start        string
		GraceMinutes int
		Notes        *string
	}
	err := db.Raw(`
		SELECT id, work_date::text AS work_date, check_in_at, check_out_at, to_char(expected_end,'HH24:MI') AS expected_end,
		       to_char(expected_start,'HH24:MI') AS start, grace_minutes, notes
		  FROM attendance_records
		 WHERE business_id = ? AND user_id = ? AND status = 'present' AND check_in_at > ?
		 ORDER BY check_in_at DESC LIMIT 1 FOR UPDATE`, bid, uid, now.Add(-24*time.Hour)).Scan(&rec).Error
	if err != nil {
		fail(c, err)
		return
	}
	if rec.ID == uuid.Nil {
		response.Err(c, usererr.WithMessage(usererr.CodeConflict, "You have not checked in today, so there is nothing to check out of.", nil))
		return
	}
	if rec.CheckOutAt != nil {
		r, err := h.one(db, bid, rec.ID)
		if err != nil {
			fail(c, err)
			return
		}
		response.Success(c, 200, "You have already checked out.", r)
		return
	}
	start, _ := att.ParseClock(rec.Start)
	end, _ := att.ParseClock(rec.ExpectedEnd)
	f := att.Compute(rec.WorkDate, att.Rules{Start: start, End: end, GraceMinutes: rec.GraceMinutes}, rec.CheckInAt, &now)
	notes := rec.Notes
	if n := nullable(in.Notes); n != nil {
		joined := *n
		if notes != nil {
			joined = *notes + "\n" + *n
		}
		notes = &joined
	}
	if err := db.Exec(`UPDATE attendance_records
		   SET check_out_at = ?, early_minutes = ?, worked_minutes = ?, notes = ?, version = version + 1
		 WHERE id = ?`, now.UTC(), f.EarlyMinutes, f.WorkedMinutes, notes, rec.ID).Error; err != nil {
		fail(c, err)
		return
	}
	r, err := h.one(db, bid, rec.ID)
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 200, fmt.Sprintf("Checked out. You worked %dh %02dm today.", f.WorkedMinutes/60, f.WorkedMinutes%60), r)
}

// ── Register ──────────────────────────────────────────────────────────────

func dateRange(c *gin.Context) (from, to string, err error) {
	today := att.WorkDate(time.Now())
	from, to = c.DefaultQuery("from", today), c.DefaultQuery("to", today)
	f, err1 := time.Parse("2006-01-02", from)
	t, err2 := time.Parse("2006-01-02", to)
	if err1 != nil || err2 != nil {
		return "", "", usererr.Field("from", "Use dates in the form YYYY-MM-DD.", errors.Join(err1, err2))
	}
	if t.Before(f) {
		return "", "", usererr.Field("to", "The end date must be on or after the start date.", nil)
	}
	if t.Sub(f) > 92*24*time.Hour {
		return "", "", usererr.Field("to", "Choose a period of up to three months.", nil)
	}
	return from, to, nil
}

// GET /attendance/records?from=&to=&user_id=&store_id= — staff see only their own.
func (h *Handler) List(c *gin.Context) {
	bid, uid, owner := ids(c)
	from, to, err := dateRange(c)
	if err != nil {
		response.Err(c, err)
		return
	}
	q := h.tx(c).Table(recordFrom).Select(recordSelect).
		Where("r.business_id = ? AND r.work_date BETWEEN ?::date AND ?::date", bid, from, to)
	if !owner {
		q = q.Where("r.user_id = ?", uid)
	} else if v := c.Query("user_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			response.Err(c, usererr.Field("user_id", "Choose a staff member from the list.", err))
			return
		}
		q = q.Where("r.user_id = ?", id)
	}
	if v := c.Query("store_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			response.Err(c, usererr.Field("store_id", "Choose a branch from the list.", err))
			return
		}
		q = q.Where("r.store_id = ?", id)
	}
	var rs []Record
	if err := q.Order("r.work_date DESC, staff_name").Limit(2000).Scan(&rs).Error; err != nil {
		fail(c, err)
		return
	}
	response.OK(c, finish(rs))
}

type SummaryRow struct {
	UserID        uuid.UUID `json:"user_id"`
	Name          string    `json:"name"`
	Present       int       `json:"present"`
	Late          int       `json:"late"`
	LeftEarly     int       `json:"left_early"`
	Absent        int       `json:"absent"`
	Leave         int       `json:"leave"`
	WorkedMinutes int       `json:"worked_minutes"`
	LateMinutes   int       `json:"late_minutes"`
}

// GET /attendance/summary?from=&to= (owner)
func (h *Handler) Summary(c *gin.Context) {
	bid, _, _ := ids(c)
	from, to, err := dateRange(c)
	if err != nil {
		response.Err(c, err)
		return
	}
	var rows []SummaryRow
	err = h.tx(c).Raw(`
		SELECT bu.user_id, trim(u.first_name || ' ' || u.last_name) AS name,
		       count(r.id) FILTER (WHERE r.status = 'present') AS present,
		       count(r.id) FILTER (WHERE r.late_minutes > 0) AS late,
		       count(r.id) FILTER (WHERE r.early_minutes > 0) AS left_early,
		       count(r.id) FILTER (WHERE r.status = 'absent') AS absent,
		       count(r.id) FILTER (WHERE r.status = 'leave') AS leave,
		       coalesce(sum(r.worked_minutes), 0) AS worked_minutes,
		       coalesce(sum(r.late_minutes), 0) AS late_minutes
		  FROM business_users bu
		  JOIN users u ON u.id = bu.user_id
		  LEFT JOIN attendance_records r ON r.business_id = bu.business_id AND r.user_id = bu.user_id
		       AND r.work_date BETWEEN ?::date AND ?::date
		 WHERE bu.business_id = ? AND (bu.is_active OR r.id IS NOT NULL)
		 GROUP BY bu.user_id, u.first_name, u.last_name
		 ORDER BY name`, from, to, bid).Scan(&rows).Error
	if err != nil {
		fail(c, err)
		return
	}
	response.OK(c, gin.H{"from": from, "to": to, "staff": rows})
}

// ── Owner corrections ─────────────────────────────────────────────────────

type amendInput struct {
	Status     *string    `json:"status"`
	CheckInAt  *time.Time `json:"check_in_at"`
	CheckOutAt *time.Time `json:"check_out_at"`
	ClearOut   bool       `json:"clear_check_out"`
	StoreID    *uuid.UUID `json:"store_id"`
	Notes      *string    `json:"notes"`
	Reason     string     `json:"reason"`
	Version    int        `json:"version"`
	// create only
	UserID   uuid.UUID `json:"user_id"`
	WorkDate string    `json:"work_date"`
}

var validStatus = map[string]bool{"present": true, "absent": true, "leave": true, "off": true}

func snapshot(r *Record) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"status": r.Status, "check_in_at": r.CheckInAt, "check_out_at": r.CheckOutAt, "store_id": r.StoreID,
		"notes": r.Notes, "late_minutes": r.LateMinutes, "early_minutes": r.EarlyMinutes, "worked_minutes": r.WorkedMinutes,
	})
	return b
}

// shape validates the record's times against its status and computes figures.
func shape(date string, rules att.Rules, status string, in, out *time.Time) (att.Figures, error) {
	if !validStatus[status] {
		return att.Figures{}, usererr.Field("status", "Choose present, absent, on leave or day off.", nil)
	}
	if status != "present" {
		return att.Figures{}, nil
	}
	if in == nil {
		return att.Figures{}, usererr.Field("check_in_at", "Enter the time they arrived.", nil)
	}
	if err := att.ValidateTimes(date, *in, out); err != nil {
		return att.Figures{}, usererr.Field("check_in_at", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".", err)
	}
	return att.Compute(date, rules, *in, out), nil
}

// POST /attendance/records (owner) — add a missing day for a staff member.
func (h *Handler) Create(c *gin.Context) {
	bid, uid, _ := ids(c)
	var in amendInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if len(strings.TrimSpace(in.Reason)) < 3 {
		response.Err(c, usererr.Field("reason", "Say why you are adding this record.", nil))
		return
	}
	day, err := time.Parse("2006-01-02", in.WorkDate)
	if err != nil {
		response.Err(c, usererr.Field("work_date", "Choose the day.", err))
		return
	}
	if day.After(time.Now().In(att.Lagos)) {
		response.Err(c, usererr.Field("work_date", "You cannot record attendance for a future day.", nil))
		return
	}
	db := h.tx(c)
	var member int64
	if err := db.Table("business_users").Where("business_id = ? AND user_id = ?", bid, in.UserID).Count(&member).Error; err != nil {
		fail(c, err)
		return
	}
	if member == 0 {
		response.Err(c, usererr.Field("user_id", "Choose a staff member of this business.", nil))
		return
	}
	status := "present"
	if in.Status != nil {
		status = *in.Status
	}
	_, rules, err := loadSettings(db, bid)
	if err != nil {
		fail(c, err)
		return
	}
	f, err := shape(in.WorkDate, rules, status, in.CheckInAt, in.CheckOutAt)
	if err != nil {
		response.Err(c, err)
		return
	}
	in1, out1 := in.CheckInAt, in.CheckOutAt
	if status != "present" {
		in1, out1 = nil, nil
	}
	// gorm cannot scan a single UUID column into a bare uuid.UUID (it is an
	// array type), so the new ID is read through a struct.
	var ret struct{ ID uuid.UUID }
	if err := db.Raw(`
		INSERT INTO attendance_records (business_id, user_id, store_id, work_date, status, check_in_at, check_out_at,
		       expected_start, expected_end, grace_minutes, late_minutes, early_minutes, worked_minutes, notes, source, recorded_by)
		VALUES (?, ?, ?, ?::date, ?, ?, ?, ?::time, ?::time, ?, ?, ?, ?, ?, 'owner', ?)
		ON CONFLICT ON CONSTRAINT attendance_one_per_day DO NOTHING RETURNING id`,
		bid, in.UserID, in.StoreID, in.WorkDate, status, in1, out1, rules.Start.String(), rules.End.String(), rules.GraceMinutes,
		f.LateMinutes, f.EarlyMinutes, f.WorkedMinutes, in.Notes, uid).Scan(&ret).Error; err != nil {
		fail(c, err)
		return
	}
	id := ret.ID
	if id == uuid.Nil {
		response.Err(c, usererr.WithMessage(usererr.CodeDuplicateRecord,
			"There is already a record for this person on that day. Open it and correct it instead.", nil))
		return
	}
	r, err := h.one(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	if err := db.Exec(`INSERT INTO attendance_amendments (record_id, business_id, changed_by, action, reason, after)
		VALUES (?, ?, ?, 'created', ?, ?::jsonb)`, id, bid, uid, strings.TrimSpace(in.Reason), string(snapshot(r))).Error; err != nil {
		fail(c, err)
		return
	}
	response.Success(c, 201, "Attendance record added.", r)
}

// PATCH /attendance/records/:id (owner) — correct a record. The reason and the
// before/after values are kept in the amendment log.
func (h *Handler) Amend(c *gin.Context) {
	bid, uid, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	var in amendInput
	if err := c.ShouldBindJSON(&in); err != nil {
		response.Err(c, err)
		return
	}
	if len(strings.TrimSpace(in.Reason)) < 3 {
		response.Err(c, usererr.Field("reason", "Say why you are changing this record.", nil))
		return
	}
	db := h.tx(c)
	if err := db.Exec("SELECT 1 FROM attendance_records WHERE id = ? AND business_id = ? FOR UPDATE", id, bid).Error; err != nil {
		fail(c, err)
		return
	}
	cur, err := h.one(db, bid, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.Err(c, usererr.WithMessage(usererr.CodeNotFound, "This attendance record was not found.", err))
		return
	} else if err != nil {
		fail(c, err)
		return
	}
	if in.Version != cur.Version {
		response.Err(c, usererr.WithMessage(usererr.CodeConflict,
			"Someone changed this record while you were editing. Reload it and try again.", nil))
		return
	}
	status, checkIn, checkOut, storeID, notes := cur.Status, cur.CheckInAt, cur.CheckOutAt, cur.StoreID, cur.Notes
	if in.Status != nil {
		status = *in.Status
	}
	if in.CheckInAt != nil {
		checkIn = in.CheckInAt
	}
	if in.CheckOutAt != nil {
		checkOut = in.CheckOutAt
	}
	if in.ClearOut {
		checkOut = nil
	}
	if in.StoreID != nil {
		storeID = in.StoreID
	}
	if in.Notes != nil {
		notes = nullable(*in.Notes)
	}
	if status != "present" {
		checkIn, checkOut = nil, nil
	}
	start, _ := att.ParseClock(cur.ExpectedStart)
	end, _ := att.ParseClock(cur.ExpectedEnd)
	f, err := shape(cur.WorkDate, att.Rules{Start: start, End: end, GraceMinutes: cur.GraceMinutes}, status, checkIn, checkOut)
	if err != nil {
		response.Err(c, err)
		return
	}
	if err := db.Exec(`UPDATE attendance_records
		   SET status = ?, check_in_at = ?, check_out_at = ?, store_id = ?, notes = ?,
		       late_minutes = ?, early_minutes = ?, worked_minutes = ?, version = version + 1
		 WHERE id = ? AND business_id = ?`,
		status, checkIn, checkOut, storeID, notes, f.LateMinutes, f.EarlyMinutes, f.WorkedMinutes, id, bid).Error; err != nil {
		fail(c, err)
		return
	}
	after, err := h.one(db, bid, id)
	if err != nil {
		fail(c, err)
		return
	}
	if err := db.Exec(`INSERT INTO attendance_amendments (record_id, business_id, changed_by, action, reason, before, after)
		VALUES (?, ?, ?, 'updated', ?, ?::jsonb, ?::jsonb)`, id, bid, uid, strings.TrimSpace(in.Reason),
		string(snapshot(cur)), string(snapshot(after))).Error; err != nil {
		fail(c, err)
		return
	}
	after.Amended = true
	response.Success(c, 200, "Attendance record corrected. The change has been logged.", after)
}

type Amendment struct {
	ID        uuid.UUID       `json:"id"`
	Action    string          `json:"action"`
	Reason    string          `json:"reason"`
	ChangedBy string          `json:"changed_by"`
	Before    json.RawMessage `json:"before"`
	After     json.RawMessage `json:"after"`
	CreatedAt time.Time       `json:"created_at"`
}

// GET /attendance/records/:id/amendments (owner)
func (h *Handler) Amendments(c *gin.Context) {
	bid, _, _ := ids(c)
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Err(c, usererr.New(usererr.CodeNotFound, err))
		return
	}
	var rows []Amendment
	if err := h.tx(c).Raw(`
		SELECT a.id, a.action, a.reason, coalesce(trim(u.first_name || ' ' || u.last_name), 'Removed user') AS changed_by,
		       a.before, a.after, a.created_at
		  FROM attendance_amendments a LEFT JOIN users u ON u.id = a.changed_by
		 WHERE a.record_id = ? AND a.business_id = ?
		 ORDER BY a.created_at`, id, bid).Scan(&rows).Error; err != nil {
		fail(c, err)
		return
	}
	response.OK(c, rows)
}
