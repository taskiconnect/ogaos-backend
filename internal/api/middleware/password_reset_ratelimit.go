// internal/api/middleware/password_reset_ratelimit.go
package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"gorm.io/gorm"
)

// PasswordResetRateLimiter applies a fixed-window limit per client IP and, when
// emailLimit > 0, per email address (hashed — raw emails are never stored).
//
// It counts in the request_rate_windows table (migration 000023), so it works
// while Redis is disabled. A per-email 429 is returned whether or not the
// account exists, so it cannot be used to enumerate accounts. Database errors
// fail open; the service layer still enforces a per-user cooldown.
func PasswordResetRateLimiter(
	db *gorm.DB, scope string, ipLimit, emailLimit int, window time.Duration,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		type bucket struct {
			key   string
			limit int
		}
		buckets := []bucket{{
			key:   fmt.Sprintf("pwreset:%s:ip:%s", scope, resetClientIP(c)),
			limit: ipLimit,
		}}

		if emailLimit > 0 {
			var body struct {
				Email string `json:"email"`
			}
			// ShouldBindBodyWith caches the body, so the handler can bind it again.
			if err := c.ShouldBindBodyWith(&body, binding.JSON); err == nil {
				if e := strings.ToLower(strings.TrimSpace(body.Email)); e != "" {
					sum := sha256.Sum256([]byte(e))
					buckets = append(buckets, bucket{
						key:   fmt.Sprintf("pwreset:%s:email:%s", scope, hex.EncodeToString(sum[:])),
						limit: emailLimit,
					})
				}
			}
		}

		for _, b := range buckets {
			exceeded, retryAfter := hit(db, b.key, b.limit, window)
			if exceeded {
				c.Header("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
				c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
					"success": false,
					"message": "too many requests, please try again later",
				})
				return
			}
		}
		c.Next()
	}
}

// hit atomically counts one request in the key's current window and reports
// whether the limit has been exceeded. An expired window restarts at 1.
func hit(db *gorm.DB, key string, limit int, window time.Duration) (bool, time.Duration) {
	var row struct {
		Hits      int
		ExpiresAt time.Time
	}
	err := db.Raw(`
		INSERT INTO request_rate_windows (key, hits, expires_at)
		VALUES (?, 1, now() + (? * interval '1 second'))
		ON CONFLICT (key) DO UPDATE SET
			hits       = CASE WHEN request_rate_windows.expires_at <= now()
			                  THEN 1 ELSE request_rate_windows.hits + 1 END,
			expires_at = CASE WHEN request_rate_windows.expires_at <= now()
			                  THEN EXCLUDED.expires_at ELSE request_rate_windows.expires_at END
		RETURNING hits, expires_at
	`, key, int(window.Seconds())).Scan(&row).Error
	if err != nil {
		log.Printf("[RATELIMIT] %s: %v", key, err)
		return false, 0
	}
	if row.Hits <= limit {
		return false, 0
	}
	retry := time.Until(row.ExpiresAt)
	if retry < time.Second {
		retry = time.Second
	}
	return true, retry
}

// resetClientIP prefers Fly-Client-IP because routes.go calls SetTrustedProxies(nil),
// which would otherwise make every request appear to come from the platform's proxy.
// If you already have a client-IP helper used by your other limiters, swap it in here.
func resetClientIP(c *gin.Context) string {
	if ip := strings.TrimSpace(c.GetHeader("Fly-Client-IP")); ip != "" {
		return ip
	}
	return c.ClientIP()
}
