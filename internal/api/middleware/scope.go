package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BusinessScope prevents cross-business data access.
// Validates that any :business_id URL param matches the JWT's business_id.
// Platform admins bypass this check entirely.
func BusinessScope(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		isPlatform, _ := c.Get(ContextKeyIsPlatform)
		if isPlatform == true {
			c.Next()
			return
		}

		ctxBID, exists := c.Get(ContextKeyBusinessID)
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": "authentication required",
			})
			return
		}

		jwtBID, ok := ctxBID.(uuid.UUID)
		if !ok {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"success": false,
				"message": "invalid business_id claim",
			})
			return
		}

		if paramID := c.Param("business_id"); paramID != "" {
			paramBID, err := uuid.Parse(paramID)
			if err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"success": false,
					"message": "invalid business_id parameter",
				})
				return
			}

			if paramBID != jwtBID {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"success": false,
					"message": "access denied: resource belongs to a different business",
				})
				return
			}
		}

		c.Set(ContextKeyBusinessID, jwtBID)
		c.Next()
	}
}
