package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"io"
	"net/http"
	"ogaos-backend/internal/domain/models"
	"strings"
	"time"
)

func ActiveAccount(db *gorm.DB, admin bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if admin {
			var a models.PlatformAdmin
			if err := db.Where("id = ? AND is_active = true", c.MustGet("admin_id")).First(&a).Error; err != nil {
				c.AbortWithStatusJSON(401, gin.H{"message": "Account unavailable"})
				return
			}
			c.Set("role", "platform_"+a.Role)
		} else {
			var m models.BusinessUser
			err := db.Joins("JOIN users ON users.id=business_users.user_id AND users.is_active=true").Joins("JOIN businesses ON businesses.id=business_users.business_id AND businesses.status='active'").Where("business_users.user_id=? AND business_users.business_id=? AND business_users.is_active=true", c.MustGet("user_id"), c.MustGet("business_id")).First(&m).Error
			if err != nil {
				c.AbortWithStatusJSON(401, gin.H{"message": "Account unavailable"})
				return
			}
			c.Set("role", m.Role)
		}
		c.Next()
	}
}
func RequestSafety(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 30<<20)
		if strings.Contains(c.Request.URL.Path, "/auth/") {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		}
		c.Next()
	}
}

// Database limits work across replicas, even when Redis is not configured.
func SharedLimit(db *gorm.DB, key string, limit int, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity := rateLimitIP(c)
		if v, ok := c.Get("user_id"); ok {
			identity = v.(uuid.UUID).String()
		}
		if v, ok := c.Get("admin_id"); ok {
			identity = "admin:" + v.(uuid.UUID).String()
		}
		sum := sha256.Sum256([]byte(key + ":" + identity))
		var n int
		err := db.WithContext(c.Request.Context()).Raw(`INSERT INTO request_rate_windows(key,hits,expires_at) VALUES(?,1,now()+(? * interval '1 second')) ON CONFLICT(key) DO UPDATE SET hits=CASE WHEN request_rate_windows.expires_at<=now() THEN 1 ELSE request_rate_windows.hits+1 END, expires_at=CASE WHEN request_rate_windows.expires_at<=now() THEN EXCLUDED.expires_at ELSE request_rate_windows.expires_at END RETURNING hits`, hex.EncodeToString(sum[:]), int(window.Seconds())).Scan(&n).Error
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"message": "Request protection unavailable"})
			return
		}
		if n > limit {
			c.Header("Retry-After", "60")
			c.AbortWithStatusJSON(429, gin.H{"message": "Too many requests. Please wait before trying again."})
			return
		}
		c.Next()
	}
}

type bufferedWriter struct {
	gin.ResponseWriter
	body   bytes.Buffer
	status int
}

func (w *bufferedWriter) WriteHeader(n int) { w.status = n }
func (w *bufferedWriter) WriteHeaderNow() {
	if w.status == 0 {
		w.status = 200
	}
}
func (w *bufferedWriter) Write(b []byte) (int, error)       { w.WriteHeaderNow(); return w.body.Write(b) }
func (w *bufferedWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *bufferedWriter) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *bufferedWriter) Size() int     { return w.body.Len() }
func (w *bufferedWriter) Written() bool { return w.status != 0 }
func (w *bufferedWriter) Flush()        { w.WriteHeaderNow() }

var rollbackResponse = errors.New("rollback response")

// Response and financial writes commit together. Lost responses can be replayed safely.
func DurableWrites(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := strings.TrimPrefix(c.Request.URL.Path, "/api/v1/")
		eligible := false
		for _, prefix := range []string{"sales", "debts", "invoices", "products", "customers", "expenses", "stores", "attendance", "fees", "events", "admin/messages", "subscriptions/initiate"} {
			if path == prefix || strings.HasPrefix(path, prefix+"/") {
				eligible = true
			}
		}
		if !eligible || c.Request.Method == "GET" || strings.HasPrefix(c.GetHeader("Content-Type"), "multipart/") {
			c.Next()
			return
		}
		key, err := uuid.Parse(c.GetHeader("X-Idempotency-Key"))
		if err != nil {
			c.AbortWithStatusJSON(400, gin.H{"message": "X-Idempotency-Key must be a UUID"})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
		if err != nil || len(raw) > 1<<20 {
			c.AbortWithStatusJSON(413, gin.H{"message": "Request exceeds 1 MB"})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))
		actor, _ := c.Get("user_id")
		table := "businesses"
		lockID, _ := c.Get("business_id")
		if a, ok := c.Get("admin_id"); ok {
			actor = a
			table = "platform_admins"
			lockID = a
		}
		scope := actor.(uuid.UUID).String()
		fingerprint := sha256.Sum256(append([]byte(c.Request.Method+":"+c.Request.URL.RequestURI()+":"), raw...))
		hash := hex.EncodeToString(fingerprint[:])
		original := c.Writer
		buffer := &bufferedWriter{ResponseWriter: original}
		c.Writer = buffer
		defer func() { c.Writer = original }()
		err = db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT id FROM "+table+" WHERE id=? FOR UPDATE", lockID).Error; err != nil {
				return err
			}
			var old struct {
				Fingerprint string
				Status      int
				Body        []byte
			}
			r := tx.Table("request_results").Where("scope=? AND key=?", scope, key).Take(&old)
			if r.Error == nil {
				if old.Fingerprint != hash {
					c.AbortWithStatusJSON(409, gin.H{"message": "This request key was already used for different data"})
					return rollbackResponse
				}
				buffer.status = old.Status
				buffer.body.Write(old.Body)
				c.Header("Content-Type", "application/json")
				c.Header("Idempotency-Replayed", "true")
				c.Abort()
				return nil
			}
			if !errors.Is(r.Error, gorm.ErrRecordNotFound) {
				return r.Error
			}
			// Foreign IDs must belong to this business, including every sale/invoice item.
			if table == "businesses" && len(raw) > 0 {
				var body map[string]json.RawMessage
				if json.Unmarshal(raw, &body) != nil {
					c.AbortWithStatusJSON(400, gin.H{"message": "Invalid JSON"})
					return rollbackResponse
				}
				refs := []map[string]json.RawMessage{body}
				var items []map[string]json.RawMessage
				_ = json.Unmarshal(body["items"], &items)
				refs = append(refs, items...)
				for _, ref := range refs {
					for field, t := range map[string]string{"customer_id": "customers", "product_id": "products", "store_id": "stores", "invoice_id": "invoices"} {
						if v, ok := ref[field]; ok && string(v) != "null" {
							var id uuid.UUID
							if json.Unmarshal(v, &id) != nil {
								c.AbortWithStatusJSON(400, gin.H{"message": "Invalid reference"})
								return rollbackResponse
							}
							var count int64
							if err := tx.Table(t).Where("id=? AND business_id=?", id, lockID).Count(&count).Error; err != nil {
								return err
							}
							if count != 1 {
								c.AbortWithStatusJSON(400, gin.H{"message": "Reference does not belong to this business"})
								return rollbackResponse
							}
						}
					}
				}
			}
			c.Set("request_transaction", tx)
			c.Next()
			if buffer.Status() >= 400 {
				return rollbackResponse
			}
			return tx.Exec("INSERT INTO request_results(scope,key,fingerprint,status,body) VALUES(?,?,?,?,?)", scope, key, hash, buffer.Status(), buffer.body.Bytes()).Error
		})
		if err != nil && !errors.Is(err, rollbackResponse) {
			c.Writer = original
			c.AbortWithStatusJSON(503, gin.H{"message": "Operation could not be confirmed. Retry using the same request key."})
			return
		}
		original.WriteHeader(buffer.Status())
		_, _ = original.Write(buffer.body.Bytes())
	}
}
