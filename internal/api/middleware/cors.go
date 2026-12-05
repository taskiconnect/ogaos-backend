// internal/api/middleware/cors.go
package middleware

import (
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

func CORSMiddleware(allowedOrigins []string) gin.HandlerFunc {
	merged := allowedOrigins

	return cors.New(cors.Config{
		AllowOrigins:     merged,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "X-Idempotency-Key", "Accept"},
		ExposeHeaders:    []string{"Content-Length", "Retry-After", "Idempotency-Replayed"},
		AllowCredentials: true, // needed for cookies (refresh token)
		MaxAge:           12 * time.Hour,
	})
}
