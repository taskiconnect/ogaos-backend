package reports

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/pkg/errmonitor"
)

// The job runs every few minutes. Most runs find nothing to do and cost one
// small query; the in-memory set below avoids even that once a period is
// complete on this instance. The unique key (business, type, start) makes the
// work safe if two instances run at the same time.

const batchSize = 200

var (
	doneMu sync.Mutex
	done   = map[string]bool{} // period keys fully generated and final on this instance
)

// RunDue creates missing summaries for the periods due at now and finalises
// summaries whose period has since closed.
func RunDue(ctx context.Context, db *gorm.DB, now time.Time) {
	for _, p := range Due(now) {
		key := p.Key()
		doneMu.Lock()
		skip := done[key]
		doneMu.Unlock()
		if skip {
			continue
		}
		created, err := generate(ctx, db, p, now)
		if err != nil {
			report("generate", p, err)
			continue
		}
		finalised, err := finalise(ctx, db, p, now)
		if err != nil {
			report("finalise", p, err)
			continue
		}
		if created > 0 || finalised > 0 {
			slog.Info("business summaries updated", "period", key, "created", created, "finalised", finalised)
		}
		if !now.Before(p.End) && created == 0 && finalised == 0 {
			doneMu.Lock()
			done[key] = true
			doneMu.Unlock()
		}
	}
}

func report(stage string, p Period, err error) {
	slog.Error("business summaries failed", "stage", stage, "period", p.Key(), "internal_error", err.Error())
	errmonitor.Default.Record(errmonitor.Event{Code: "REPORT_JOB_FAILED", Category: "internal", Severity: "error", Route: "job:reports:" + stage})
}

// generate creates summaries for active businesses that do not have one yet.
func generate(ctx context.Context, db *gorm.DB, p Period, now time.Time) (int, error) {
	created := 0
	for {
		var ids []uuid.UUID
		err := db.WithContext(ctx).Raw(`
			SELECT b.id FROM businesses b
			 WHERE b.status = 'active' AND b.created_at < ?
			   AND NOT EXISTS (SELECT 1 FROM business_reports r
			                    WHERE r.business_id = b.id AND r.period_type = ? AND r.period_start = ?)
			 ORDER BY b.id LIMIT ?`, p.End.UTC(), p.Type, p.Start.Format("2006-01-02"), batchSize).Scan(&ids).Error
		if err != nil {
			return created, err
		}
		if len(ids) == 0 {
			return created, nil
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return created, err
			}
			data, err := Build(ctx, db, id, p, now)
			if err != nil {
				return created, err
			}
			body, _ := json.Marshal(data)
			res := db.WithContext(ctx).Exec(`
				INSERT INTO business_reports (business_id, period_type, period_start, period_end, data, is_final, generated_at)
				VALUES (?, ?, ?, ?, ?::jsonb, ?, ?)
				ON CONFLICT (business_id, period_type, period_start) DO NOTHING`,
				id, p.Type, p.Start.Format("2006-01-02"), p.LastDay().Format("2006-01-02"), string(body), data.Period.Final, now.UTC())
			if res.Error != nil {
				return created, res.Error
			}
			created += int(res.RowsAffected)
		}
		if len(ids) < batchSize {
			return created, nil
		}
	}
}

// finalise recomputes summaries published before the period closed (at 23:55),
// so sales recorded in the last minutes are included.
func finalise(ctx context.Context, db *gorm.DB, p Period, now time.Time) (int, error) {
	if now.Before(p.End) {
		return 0, nil
	}
	n := 0
	for {
		var rows []struct {
			ID         uuid.UUID
			BusinessID uuid.UUID
		}
		err := db.WithContext(ctx).Raw(`
			SELECT id, business_id FROM business_reports
			 WHERE period_type = ? AND period_start = ? AND NOT is_final
			 ORDER BY id LIMIT ?`, p.Type, p.Start.Format("2006-01-02"), batchSize).Scan(&rows).Error
		if err != nil || len(rows) == 0 {
			return n, err
		}
		for _, r := range rows {
			data, err := Build(ctx, db, r.BusinessID, p, now)
			if err != nil {
				return n, err
			}
			body, _ := json.Marshal(data)
			if err := db.WithContext(ctx).Exec(`UPDATE business_reports SET data = ?::jsonb, is_final = true, generated_at = ? WHERE id = ?`,
				string(body), now.UTC(), r.ID).Error; err != nil {
				return n, err
			}
			n++
		}
	}
}
