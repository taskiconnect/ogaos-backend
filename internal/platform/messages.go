package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"ogaos-backend/internal/pkg/requestdb"
	"strings"
)

type messageRequest struct {
	Subject  string      `json:"subject"`
	Document Document    `json:"document"`
	UserIDs  []uuid.UUID `json:"user_ids"`
	All      bool        `json:"all"`
	// Channels. InApp defaults to true when omitted (older admin screens).
	InApp        *bool  `json:"in_app"`
	Popup        bool   `json:"popup"` // in-app message also opens as a pop-up
	Email        bool   `json:"email"`
	Confirmation string `json:"confirmation"`
}

func (r *messageRequest) normalise() error {
	if r.InApp == nil {
		t := true
		r.InApp = &t
	}
	if !*r.InApp {
		r.Popup = false
	}
	if !*r.InApp && !r.Email {
		return fmt.Errorf("Choose how to send this message: in the app, by email, or both")
	}
	return nil
}

type recipient struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	FirstName string    `json:"first_name"`
	LastName  string    `json:"last_name"`
}

func adminAllowed(c *gin.Context) bool {
	r := c.GetString("role")
	if r != "platform_super_admin" && r != "platform_support" {
		c.AbortWithStatusJSON(403, gin.H{"message": "Support or super administrator required"})
		return false
	}
	return true
}
func recipients(db *gorm.DB, r messageRequest) ([]recipient, error) {
	q := db.Table("users").Where("is_active=true")
	if !r.All {
		if len(r.UserIDs) == 0 || len(r.UserIDs) > 1000 {
			return nil, fmt.Errorf("Select 1 to 1000 users")
		}
		q = q.Where("id IN ?", r.UserIDs)
	}
	var users []recipient
	err := q.Select("id,email,first_name,last_name").Order("id").Limit(10001).Find(&users).Error
	if len(users) > 10000 {
		return nil, fmt.Errorf("Audience exceeds 10000; select a smaller group")
	}
	return users, err
}
func digest(r messageRequest, users []recipient) string {
	r.Confirmation = ""
	data, _ := json.Marshal(struct {
		Request    messageRequest
		Recipients []recipient
	}{r, users})
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
func Register(db *gorm.DB, user, admin *gin.RouterGroup) {
	admin.GET("/messages/recipients", func(c *gin.Context) {
		if !adminAllowed(c) {
			return
		}
		var users []recipient
		q := db.Table("users").Where("is_active=true")
		if term := strings.TrimSpace(c.Query("q")); term != "" {
			q = q.Where("email ILIKE ? OR first_name ILIKE ? OR last_name ILIKE ?", "%"+term+"%", "%"+term+"%", "%"+term+"%")
		}
		if err := q.Select("id,email,first_name,last_name").Order("email").Limit(50).Find(&users).Error; err != nil {
			c.JSON(503, gin.H{"message": "Recipients unavailable"})
			return
		}
		c.JSON(200, gin.H{"data": users})
	})
	admin.POST("/messages/preview", func(c *gin.Context) {
		if !adminAllowed(c) {
			return
		}
		var r messageRequest
		if c.ShouldBindJSON(&r) != nil {
			c.JSON(400, gin.H{"message": "Invalid request"})
			return
		}
		if err := r.normalise(); err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		if _, err := Render(r.Document); err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		users, err := recipients(requestdb.Get(c, db), r)
		if err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		c.JSON(200, gin.H{"data": gin.H{"count": len(users), "confirmation": digest(r, users)}})
	})
	admin.POST("/messages", func(c *gin.Context) {
		if !adminAllowed(c) {
			return
		}
		var r messageRequest
		if c.ShouldBindJSON(&r) != nil || len(strings.TrimSpace(r.Subject)) == 0 || len(r.Subject) > 160 {
			c.JSON(400, gin.H{"message": "Subject must contain 1 to 160 bytes"})
			return
		}
		if err := r.normalise(); err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		html, err := Render(r.Document)
		if err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		tx := requestdb.Get(c, db)
		users, err := recipients(tx, r)
		if err != nil || len(users) == 0 {
			c.JSON(400, gin.H{"message": "No valid recipients"})
			return
		}
		if r.Confirmation != digest(r, users) {
			c.JSON(409, gin.H{"message": "Preview the current message and audience before sending"})
			return
		}
		id := uuid.New()
		err = tx.Exec("INSERT INTO platform_messages(id,admin_id,subject,document,html,in_app,popup,email,recipient_count) VALUES(?,?,?,?::jsonb,?,?,?,?,?)",
			id, c.MustGet("admin_id"), r.Subject, documentJSON(r.Document), html, *r.InApp, r.Popup, r.Email, len(users)).Error
		ids := make([]uuid.UUID, len(users))
		for i, u := range users {
			ids[i] = u.ID
		}
		if err == nil && *r.InApp {
			err = tx.Exec("INSERT INTO message_deliveries(message_id,user_id) SELECT ?,id FROM users WHERE id IN ?", id, ids).Error
		}
		if err == nil && r.Email {
			err = tx.Exec("INSERT INTO email_outbox(dedup_key,recipient,subject,html) SELECT ? || id::text,email,?,? FROM users WHERE id IN ? ON CONFLICT(dedup_key) DO NOTHING", "message:"+id.String()+":", r.Subject, html, ids).Error
		}

		if err != nil {
			c.JSON(503, gin.H{"message": "Message could not be queued"})
			return
		}
		c.JSON(201, gin.H{"data": gin.H{"id": id, "recipients": len(users), "in_app": *r.InApp, "popup": r.Popup, "email_queued": r.Email}})
	})
	admin.GET("/messages", func(c *gin.Context) {
		if !adminAllowed(c) {
			return
		}
		var rows []map[string]interface{}
		err := db.Raw(`SELECT m.id,m.subject,m.created_at,m.in_app,m.popup,m.email,m.recipient_count recipients,count(d.read_at) read_count FROM platform_messages m LEFT JOIN message_deliveries d ON d.message_id=m.id GROUP BY m.id ORDER BY m.created_at DESC LIMIT 100`).Scan(&rows).Error
		if err != nil {
			c.JSON(503, gin.H{"message": "History unavailable"})
			return
		}
		c.JSON(200, gin.H{"data": rows})
	})
	user.GET("/messages", func(c *gin.Context) {
		type row struct {
			ID        uuid.UUID       `json:"id"`
			Subject   string          `json:"subject"`
			Document  json.RawMessage `json:"document"`
			CreatedAt string          `json:"created_at"`
			ReadAt    *string         `json:"read_at"`
			Popup     bool            `json:"popup"`
		}
		var rows []row
		err := db.Raw(`SELECT m.id,m.subject,m.document,m.created_at::text,d.read_at::text,m.popup FROM message_deliveries d JOIN platform_messages m ON m.id=d.message_id WHERE d.user_id=? ORDER BY m.created_at DESC LIMIT 100`, c.MustGet("user_id")).Scan(&rows).Error
		if err != nil {
			c.JSON(503, gin.H{"message": "Inbox unavailable"})
			return
		}
		c.JSON(200, gin.H{"data": rows})
	})
	user.PATCH("/messages/:id/read", func(c *gin.Context) {
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"message": "Invalid ID"})
			return
		}
		r := db.Exec("UPDATE message_deliveries SET read_at=COALESCE(read_at,now()) WHERE message_id=? AND user_id=?", id, c.MustGet("user_id"))
		if r.Error != nil {
			c.JSON(503, gin.H{"message": "Update unavailable"})
			return
		}
		if r.RowsAffected == 0 {
			c.JSON(404, gin.H{"message": "Message not found"})
			return
		}
		c.JSON(200, gin.H{"success": true})
	})
	user.POST("/debts/:id/reminder", func(c *gin.Context) {
		c.JSON(503, gin.H{"message": "SMS and WhatsApp reminders are currently disabled"})
	})
	registerAccounts(db, admin)
}
