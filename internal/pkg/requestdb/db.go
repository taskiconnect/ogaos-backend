package requestdb

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func Get(c *gin.Context, fallback *gorm.DB) *gorm.DB {
	if v, ok := c.Get("request_transaction"); ok {
		return v.(*gorm.DB)
	}
	return fallback.WithContext(c.Request.Context())
}
