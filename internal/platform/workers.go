package platform

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"log"
	"ogaos-backend/internal/domain/models"
	"ogaos-backend/internal/pkg/email"
	"os"
	"strings"
	"time"
)

func enqueue(tx *gorm.DB, key, to, subject, html string) error {
	return tx.Exec("INSERT INTO email_outbox(dedup_key,recipient,subject,html) VALUES(?,?,?,?) ON CONFLICT(dedup_key) DO NOTHING", key, to, subject, html).Error
}

// Only provider email delivery needs a short polling interval; expiry runs daily.
func EmailBatch(db *gorm.DB) {
	if os.Getenv("RESEND_API_KEY") == "" || os.Getenv("EMAIL_FROM") == "" {
		return
	}
	_ = db.Exec("UPDATE email_outbox SET status='failed' WHERE status IN ('pending','processing') AND created_at<=now()-interval '23 hours'").Error
	type job struct {
		DedupKey                 string
		Attachments              json.RawMessage
		ID                       uuid.UUID
		Recipient, Subject, HTML string
		Attempts                 int
		CreatedAt                time.Time
	}
	for i := 0; i < 20; i++ {
		var j job
		r := db.Raw(`UPDATE email_outbox SET status='processing', attempts=attempts+1,available_at=now()+interval '2 minutes' WHERE id=(SELECT id FROM email_outbox WHERE status IN ('pending','processing') AND available_at<=now() AND attempts<5 AND created_at>now()-interval '23 hours' ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING *`).Scan(&j)
		if r.Error != nil || j.ID == uuid.Nil {
			return
		}
		var attachments []email.Attachment
		err := json.Unmarshal(j.Attachments, &attachments)
		if err == nil {
			err = email.SendMessage(j.Recipient, j.Subject, j.HTML, j.ID.String(), attachments...)
		}
		status := "accepted"
		if err != nil {
			status = "pending"
			if j.Attempts >= 5 {
				status = "failed"
			}
		}
		if status == "accepted" && strings.HasPrefix(j.DedupKey, "receipt:") {
			_ = db.Model(&models.Sale{}).Where("id=?", strings.TrimPrefix(j.DedupKey, "receipt:")).Update("receipt_sent_at", time.Now().UTC()).Error
		}
		if err := db.Exec("UPDATE email_outbox SET status=?,available_at=now()+interval '5 minutes' WHERE id=?", status, j.ID).Error; err != nil {
			log.Printf("email state update failed: %v", err)
		}
	}
}
func Daily(db *gorm.DB) error {
	loc := time.FixedZone("Africa/Lagos", 3600)
	day := time.Now().In(loc).Format("2006-01-02")
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(734023)").Error; err != nil {
			return err
		}
		r := tx.Exec("INSERT INTO daily_job_runs(day) VALUES(?) ON CONFLICT DO NOTHING", day)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected == 0 {
			return nil
		}
		var subs []models.Subscription
		now := time.Now().UTC()
		if err := tx.Where("plan <> 'free' AND status IN ('active','grace_period') AND (current_period_end IS NULL OR current_period_end <= ?)", now.Add(72*time.Hour)).Find(&subs).Error; err != nil {
			return err
		}
		for _, s := range subs {
			if err := tx.Exec("SELECT id FROM businesses WHERE id=? FOR UPDATE", s.BusinessID).Error; err != nil {
				return err
			}
			if err := tx.First(&s, "id=?", s.ID).Error; err != nil {
				return err
			}
			if s.Plan == "free" || (s.Status != "active" && s.Status != "grace_period") || (s.CurrentPeriodEnd != nil && s.CurrentPeriodEnd.After(now.Add(72*time.Hour))) {
				continue
			}

			expired := !s.ActiveAt(now)
			subject := "Your OgaOS subscription expires soon"
			body := "Please renew from your subscription page to keep using your paid features."
			if expired {
				subject = "Your OgaOS subscription has expired"
				body = "Your dashboard remains available. Renew your subscription to restore paid features."
				if err := tx.Model(&s).Update("status", "expired").Error; err != nil {
					return err
				}
			}
			var owners []recipient
			if err := tx.Table("users").Joins("JOIN business_users bu ON bu.user_id=users.id").Where("bu.business_id=? AND bu.role='owner' AND bu.is_active=true AND users.is_active=true", s.BusinessID).Select("users.id,users.email").Find(&owners).Error; err != nil {
				return err
			}
			for _, u := range owners {
				key := fmt.Sprintf("subscription:%s:%v:%t:%s", s.ID, s.CurrentPeriodEnd, expired, u.ID)
				var count int64
				if err := tx.Table("email_outbox").Where("dedup_key=?", key).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					continue
				}
				doc := Document{{Kind: "paragraph", Runs: []Run{{Text: body}}}}
				html, _ := Render(doc)
				id := uuid.New()
				if err := tx.Exec("INSERT INTO platform_messages(id,subject,document,html) VALUES(?,?,?::jsonb,?)", id, subject, documentJSON(doc), html).Error; err != nil {
					return err
				}
				if err := tx.Exec("INSERT INTO message_deliveries(message_id,user_id) VALUES(?,?)", id, u.ID).Error; err != nil {
					return err
				}
				if err := enqueue(tx, key, u.Email, subject, html); err != nil {
					return err
				}
			}
		}
		if err := tx.Exec("DELETE FROM request_rate_windows WHERE expires_at<now()-interval '90 days'").Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM pending_subscriptions WHERE status='pending' AND expires_at<now()-interval '90 days'").Error
	})
}
