package platform

import (
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/pkg/email"
)

// Notify sends one system notice to a user: an in-app message, plus an email
// when emailTo is set. key makes it idempotent — the same key is never sent
// twice, so a job that runs again after a crash does not repeat itself.
func Notify(tx *gorm.DB, key string, userID *uuid.UUID, emailTo, subject string, paragraphs []string) (sent bool, err error) {
	var count int64
	if err := tx.Table("email_outbox").Where("dedup_key = ?", key).Count(&count).Error; err != nil || count > 0 {
		return false, err
	}
	doc := make(Document, 0, len(paragraphs))
	for _, p := range paragraphs {
		doc = append(doc, Block{Kind: "paragraph", Runs: []Run{{Text: p}}})
	}
	html, err := Render(doc)
	if err != nil {
		return false, err
	}
	if userID != nil {
		id := uuid.New()
		if err := tx.Exec("INSERT INTO platform_messages(id,subject,document,html,in_app,email) VALUES(?,?,?::jsonb,?,true,?)",
			id, subject, documentJSON(doc), html, emailTo != "").Error; err != nil {
			return false, err
		}
		if err := tx.Exec("INSERT INTO message_deliveries(message_id,user_id) VALUES(?,?)", id, *userID).Error; err != nil {
			return false, err
		}
	}
	// The outbox row doubles as the "already sent" marker, so it is written
	// even without an email address (status 'skipped' is never picked up).
	if emailTo == "" {
		return true, tx.Exec("INSERT INTO email_outbox(dedup_key,recipient,subject,html,status) VALUES(?,'',?,?,'skipped') ON CONFLICT(dedup_key) DO NOTHING", key, subject, html).Error
	}
	return true, enqueue(tx, key, emailTo, subject, email.Intro("", subject)+html)
}
