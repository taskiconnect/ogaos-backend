package platform

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"log"
	"ogaos-backend/internal/domain/models"
	"ogaos-backend/internal/entitlement"
	"ogaos-backend/internal/pkg/email"
	"os"
	"strings"
	"time"
)

func enqueue(tx *gorm.DB, key, to, subject, html string) error {
	return enqueueFrom(tx, email.SenderForKey(key), key, to, subject, html)
}

func enqueueFrom(tx *gorm.DB, from email.Sender, key, to, subject, html string) error {
	return tx.Exec("INSERT INTO email_outbox(dedup_key,recipient,subject,html,sender) VALUES(?,?,?,?,?) ON CONFLICT(dedup_key) DO NOTHING", key, to, subject, html, string(from)).Error
}

// enqueuePersonal queues one email per person, each filled in with their own
// name, business and plan. keyPrefix + user ID keeps each one unique.
func enqueuePersonal(tx *gorm.DB, keyPrefix string, c content, people []profile) error {
	const batch = 200
	for start := 0; start < len(people); start += batch {
		end := min(start+batch, len(people))
		var sql strings.Builder
		sql.WriteString("INSERT INTO email_outbox(dedup_key,recipient,subject,html,sender) VALUES ")
		args := make([]any, 0, (end-start)*5)
		n := 0
		for _, p := range people[start:end] {
			if strings.TrimSpace(p.Email) == "" {
				continue
			}
			one := c.forPerson(p)
			body, err := one.emailBody()
			if err != nil {
				return err
			}
			if n > 0 {
				sql.WriteString(",")
			}
			sql.WriteString("(?,?,?,?,?)")
			args = append(args, keyPrefix+p.ID.String(), p.Email, one.Subject, body, c.Sender)
			n++
		}
		if n == 0 {
			continue
		}
		sql.WriteString(" ON CONFLICT(dedup_key) DO NOTHING")
		if err := tx.Exec(sql.String(), args...).Error; err != nil {
			return err
		}
	}
	return nil
}

// Only provider email delivery needs a short polling interval; expiry runs daily.
func EmailBatch(db *gorm.DB) {
	if os.Getenv("RESEND_API_KEY") == "" || !email.Configured() {
		return
	}
	_ = db.Exec("UPDATE email_outbox SET status='failed' WHERE status IN ('pending','processing') AND created_at<=now()-interval '23 hours'").Error
	type job struct {
		DedupKey                 string
		Sender                   string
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
			from := email.Sender(j.Sender)
			if !email.ValidSender(j.Sender) {
				from = email.SenderForKey(j.DedupKey)
			}
			err = email.SendMessage(from, j.Recipient, j.Subject, j.HTML, j.ID.String(), attachments...)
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
			phase := "soon" // separates the reminder, grace and expiry notices
			subject := "Your OgaOS subscription expires soon"
			body := "Please renew from your subscription page to keep using your paid features."
			if expired {
				// A package may give a few days' grace before paid features stop.
				var graceDays int
				if err := tx.Table("plans").Select("grace_days").Where("code = ?", s.Plan).Scan(&graceDays).Error; err != nil {
					return err
				}
				var graceEnd time.Time
				if s.CurrentPeriodEnd != nil {
					graceEnd = s.CurrentPeriodEnd.AddDate(0, 0, graceDays)
				}
				if s.Status == "active" && graceDays > 0 && graceEnd.After(now) {
					subject = "Your OgaOS subscription has ended"
					body = fmt.Sprintf("Your paid features stay on until %s. Renew from your subscription page to keep them.",
						graceEnd.In(loc).Format("2 January 2006"))
					if err := tx.Model(&s).Updates(map[string]any{"status": "grace_period", "grace_period_ends_at": graceEnd}).Error; err != nil {
						return err
					}
					if err := entitlement.Audit(tx, entitlement.SystemActor, &s.BusinessID, s.Plan, "grace_period_started",
						"Subscription period ended", nil, map[string]any{"grace_period_ends_at": graceEnd}); err != nil {
						return err
					}
					expired = false
					phase = "grace"
				} else {
					phase = "expired"
					subject = "Your OgaOS subscription has expired"
					body = "Your dashboard remains available. Renew your subscription to restore paid features."
					if err := tx.Model(&s).Update("status", "expired").Error; err != nil {
						return err
					}
					if err := entitlement.Audit(tx, entitlement.SystemActor, &s.BusinessID, s.Plan, "expired",
						"Subscription period ended", nil, map[string]any{"status": "expired"}); err != nil {
						return err
					}
				}
			}
			var owners []recipient
			if err := tx.Table("users").Joins("JOIN business_users bu ON bu.user_id=users.id").Where("bu.business_id=? AND bu.role='owner' AND bu.is_active=true AND users.is_active=true", s.BusinessID).Select("users.id,users.email").Find(&owners).Error; err != nil {
				return err
			}
			// The notice uses the matching template from Admin → Messages when
			// it exists, so admins can change the wording without a release.
			tpl, err := TemplateByKey(tx, map[string]string{"soon": "subscription_expiring", "grace": "subscription_grace", "expired": "subscription_expired"}[phase])
			if err != nil {
				return err
			}
			for _, u := range owners {
				key := fmt.Sprintf("subscription:%s:%v:%t:%s", s.ID, s.CurrentPeriodEnd, expired, u.ID)
				if phase == "grace" { // new notice type; older keys keep their format so nothing is re-sent
					key = fmt.Sprintf("subscription:%s:%v:grace:%s", s.ID, s.CurrentPeriodEnd, u.ID)
				}
				var count int64
				if err := tx.Table("email_outbox").Where("dedup_key=?", key).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					continue
				}
				one := personal{Subject: subject, Document: Document{{Kind: "paragraph", Runs: []Run{{Text: body}}}}}
				from := email.Support
				if tpl != nil {
					p, err := profileOf(tx, u.ID)
					if err != nil {
						return err
					}
					one = tpl.content.forPerson(p)
					from = email.Sender(tpl.Sender)
				}
				html, err := Render(one.Document)
				if err != nil {
					return err
				}
				mail, err := one.emailBody()
				if err != nil {
					return err
				}
				id := uuid.New()
				if err := tx.Exec("INSERT INTO platform_messages(id,subject,document,html,sender,label,button_label,button_url) VALUES(?,?,?::jsonb,?,?,?,?,?)",
					id, one.Subject, documentJSON(one.Document), html, string(from), one.Label, one.ButtonLabel, one.ButtonURL).Error; err != nil {
					return err
				}
				if err := tx.Exec("INSERT INTO message_deliveries(message_id,user_id) VALUES(?,?)", id, u.ID).Error; err != nil {
					return err
				}
				if err := enqueueFrom(tx, from, key, u.Email, one.Subject, mail); err != nil {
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
