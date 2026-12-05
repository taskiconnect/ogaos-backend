package middleware

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"github.com/gin-gonic/gin"
	"net"
	"os"
	"strconv"
	"time"
)

// A trusted frontend can sign its edge-verified IP. Raw X-Forwarded-For is never trusted.
func rateLimitIP(c *gin.Context) string {
	secret := os.Getenv("PROXY_SHARED_SECRET")
	ip := c.GetHeader("X-Oga-Client-IP")
	stamp := c.GetHeader("X-Oga-Client-Time")
	signature, err := hex.DecodeString(c.GetHeader("X-Oga-Client-Signature"))
	seconds, e := strconv.ParseInt(stamp, 10, 64)
	if len(secret) < 32 || net.ParseIP(ip) == nil || err != nil || e != nil || time.Now().Unix()-seconds > 60 || seconds-time.Now().Unix() > 5 {
		return c.ClientIP()
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "\n" + ip))
	if !hmac.Equal(mac.Sum(nil), signature) {
		return c.ClientIP()
	}
	return ip
}
