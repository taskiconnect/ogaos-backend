// Package response writes the standard OgaOS JSON envelopes.
//
// Success: {"success": true, "message"?: "...", "data": ...}
// Failure: see apperr.Body. Every failure goes through apperr.WriteError, so
// no helper here can send a raw engineering message to a user, even when a
// handler passes err.Error() in.
package response

import (
	"net/http"

	"github.com/gin-gonic/gin"

	apperr "ogaos-backend/internal/pkg/errors"
	"ogaos-backend/internal/pkg/usererr"
)

func OK(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func Created(c *gin.Context, data interface{}) {
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": data})
}

// Success returns data with an explicit success message.
func Success(c *gin.Context, status int, message string, data interface{}) {
	body := gin.H{"success": true, "message": message}
	if data != nil {
		body["data"] = data
	}
	c.JSON(status, body)
}

func Message(c *gin.Context, msg string) {
	c.JSON(http.StatusOK, gin.H{"success": true, "message": msg})
}

func CursorList(c *gin.Context, data interface{}, nextCursor string) {
	var next interface{} = nextCursor
	if nextCursor == "" {
		next = nil
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data, "next_cursor": next})
}

// ── Errors ────────────────────────────────────────────────────────────────────

// Err classifies err and writes the standard error response.
func Err(c *gin.Context, err error) { apperr.WriteError(c, err, 0) }

// ErrStatus is Err with the status the handler expected, used only when the
// error itself is not recognised.
func ErrStatus(c *gin.Context, status int, err error) { apperr.WriteError(c, err, status) }

// Coded responds with a specific code and its standard message.
func Coded(c *gin.Context, code usererr.Code, cause error) {
	apperr.WriteError(c, usererr.New(code, cause), 0)
}

// The helpers below keep their old signatures. The message is treated as
// untrusted: catalogued messages are translated, safe-looking ones polished,
// and anything technical replaced by the generic message for the status.

func BadRequest(c *gin.Context, msg string)   { writeMsg(c, http.StatusBadRequest, msg) }
func Unauthorized(c *gin.Context, msg string) { writeMsg(c, http.StatusUnauthorized, msg) }
func Forbidden(c *gin.Context, msg string)    { writeMsg(c, http.StatusForbidden, msg) }
func NotFound(c *gin.Context, msg string)     { writeMsg(c, http.StatusNotFound, msg) }
func Conflict(c *gin.Context, msg string)     { writeMsg(c, http.StatusConflict, msg) }

// InternalError never shows msg unless it is a catalogued message; otherwise
// msg is only logged as the internal cause.
func InternalError(c *gin.Context, msg string) { writeMsg(c, http.StatusInternalServerError, msg) }

// Error-typed variants: prefer these, they keep the original error (SQL state,
// validation details) for accurate classification and logging.
func BadRequestErr(c *gin.Context, err error)   { apperr.WriteError(c, err, http.StatusBadRequest) }
func UnauthorizedErr(c *gin.Context, err error) { apperr.WriteError(c, err, http.StatusUnauthorized) }
func ForbiddenErr(c *gin.Context, err error)    { apperr.WriteError(c, err, http.StatusForbidden) }
func NotFoundErr(c *gin.Context, err error)     { apperr.WriteError(c, err, http.StatusNotFound) }
func InternalErr(c *gin.Context, err error) {
	apperr.WriteError(c, err, http.StatusInternalServerError)
}

func writeMsg(c *gin.Context, status int, msg string) {
	apperr.WriteError(c, usererr.ClassifyMessage(msg, status, nil), status)
}
