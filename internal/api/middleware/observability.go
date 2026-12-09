package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"ogaos-backend/internal/pkg/errmonitor"
	apperr "ogaos-backend/internal/pkg/errors"
	"ogaos-backend/internal/pkg/usererr"
)

// ── Correlation IDs ───────────────────────────────────────────────────────────

var reRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// RequestID gives every request a correlation ID. A well-formed X-Request-ID
// from the client is reused so frontend and backend logs line up; otherwise a
// new one is generated. The ID is returned in the X-Request-ID header and in
// every error body so a user can quote it to support.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader("X-Request-ID")
		if !reRequestID.MatchString(id) {
			id = uuid.NewString()
		}
		c.Set(apperr.CtxRequestID, id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

// AccessLog writes one structured line per request. It records IDs, route
// patterns and timings only: never bodies, query strings or headers, which can
// carry personal data or tokens.
func AccessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		status := c.Writer.Status()
		log := apperr.Logger(c)
		args := []any{"status", status, "duration_ms", time.Since(start).Milliseconds(), "bytes", c.Writer.Size()}
		switch {
		case status >= 500:
			log.Warn("request completed", args...) // the error itself is logged at ERROR by apperr.Report
		default:
			log.Info("request completed", args...)
		}
	}
}

// ── Response standards: recovery, error guard, success messages ──────────────

// ResponseStandards must be registered before every other middleware that can
// write a response. It guarantees that:
//
//  1. A panic becomes a logged INTERNAL_ERROR with the standard envelope.
//  2. Any error response not already produced by apperr.WriteError (legacy
//     c.JSON calls, third-party middleware, plain-text errors) is rewritten
//     into the standard envelope with a safe message. The original message is
//     logged, not sent.
//  3. Successful writes on known routes carry the standard success message.
func ResponseStandards() gin.HandlerFunc {
	return func(c *gin.Context) {
		w := &standardWriter{ResponseWriter: c.Writer, c: c}
		c.Writer = w

		defer func() {
			if rec := recover(); rec != nil {
				if errors.Is(asError(rec), http.ErrAbortHandler) {
					panic(rec) // net/http's deliberate abort; let it through
				}
				apperr.Logger(c).Error("panic recovered",
					"panic", usererr.Redact(fmt.Sprint(rec)),
					"stack", string(debug.Stack()),
				)
				if w.mode != modePass {
					w.reset()
					apperr.WriteError(c, usererr.New(usererr.CodeInternal, fmt.Errorf("panic: %v", rec)), 500)
				}
			}
			w.finish()
			c.Writer = w.ResponseWriter
		}()

		c.Next()
	}
}

func asError(v any) error {
	if e, ok := v.(error); ok {
		return e
	}
	return nil
}

const (
	modeUndecided = iota
	modePass
	modeBuffer
)

type standardWriter struct {
	gin.ResponseWriter
	c      *gin.Context
	status int
	mode   int
	buf    bytes.Buffer
}

func (w *standardWriter) decide() {
	if w.mode != modeUndecided {
		return
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	ct := w.Header().Get("Content-Type")
	isJSON := ct == "" || strings.Contains(ct, "json")
	_, hasSuccess := usererr.SuccessMessage(w.c.Request.Method, w.c.FullPath())

	switch {
	case w.status >= 400:
		w.mode = modeBuffer
	case w.status < 300 && w.status != http.StatusNoContent && hasSuccess && isJSON:
		w.mode = modeBuffer
	default:
		w.mode = modePass
		w.ResponseWriter.WriteHeader(w.status)
	}
}

func (w *standardWriter) WriteHeader(code int) {
	if w.mode == modeUndecided && code > 0 {
		w.status = code
	}
}

func (w *standardWriter) WriteHeaderNow() {
	w.decide()
	if w.mode == modePass {
		w.ResponseWriter.WriteHeaderNow()
	}
}

func (w *standardWriter) Write(b []byte) (int, error) {
	w.decide()
	if w.mode == modeBuffer {
		return w.buf.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *standardWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

func (w *standardWriter) Status() int {
	if w.mode == modePass {
		return w.ResponseWriter.Status()
	}
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *standardWriter) Size() int {
	switch w.mode {
	case modePass:
		return w.ResponseWriter.Size()
	case modeBuffer:
		return w.buf.Len()
	}
	return -1
}

func (w *standardWriter) Written() bool {
	if w.mode == modePass {
		return w.ResponseWriter.Written()
	}
	return w.mode == modeBuffer
}

func (w *standardWriter) Flush() {
	if w.mode == modePass {
		w.ResponseWriter.Flush()
	}
}

func (w *standardWriter) reset() {
	w.buf.Reset()
	w.mode = modeUndecided
	w.status = 0
}

// finish writes the (possibly rewritten) buffered response.
func (w *standardWriter) finish() {
	if w.mode == modePass {
		return
	}
	if w.mode == modeUndecided {
		if w.status < 400 {
			// Nothing written. Pass on a status set with c.Status (e.g. 204)
			// so gin's final WriteHeaderNow sends it.
			if w.status != 0 {
				w.ResponseWriter.WriteHeader(w.status)
			}
			return
		}
		w.mode = modeBuffer // status set with no body (AbortWithStatus)
	}

	out := w.buf.Bytes()
	switch {
	case w.status >= 400:
		out = w.rewriteError(out)
	default:
		out = w.addSuccessMessage(out)
	}

	h := w.ResponseWriter.Header()
	h.Del("Content-Length")
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(out)
}

// Keys a legacy error body may keep; everything else is dropped because it
// could contain internal data.
var preservedErrorKeys = map[string]bool{
	"upgrade_required": true, "feature": true, "limit": true, "current": true, "plan": true,
}

func (w *standardWriter) rewriteError(body []byte) []byte {
	var obj map[string]any
	_ = json.Unmarshal(body, &obj)

	// Already standard: produced by apperr.WriteError now, or replayed from the
	// idempotency store.
	if errObj, ok := obj["error"].(map[string]any); ok {
		if _, ok := errObj["code"]; ok {
			return body
		}
	}

	raw := ""
	if obj != nil {
		if m, ok := obj["message"].(string); ok {
			raw = m
		} else if m, ok := obj["error"].(string); ok {
			raw = m
		}
	} else {
		raw = strings.TrimSpace(string(body)) // plain text, e.g. a 404 page
		if len(raw) > 500 {
			raw = raw[:500]
		}
	}

	var ue *usererr.Error
	switch {
	case w.status == http.StatusPaymentRequired && obj != nil && obj["feature"] != nil:
		ue = usererr.New(usererr.CodeFeatureNotInPlan, errors.New(raw))
	case w.status == http.StatusPaymentRequired && obj != nil && obj["limit"] != nil:
		ue = usererr.New(usererr.CodePlanLimitReached, errors.New(raw))
	case w.status == http.StatusNotFound && obj == nil:
		ue = usererr.WithMessage(usererr.CodeNotFound, "This page or action is not available.", errors.New(raw))
	default:
		ue = usererr.ClassifyMessage(raw, w.status, nil)
	}
	ue = ue.WithStatus(w.status) // the handler already chose the status; keep it
	if raw != "" {
		ue = ue.WithDetail("legacy_response")
	}

	apperr.Report(w.c, ue, nil)

	resp := map[string]any{}
	for k, v := range obj {
		if preservedErrorKeys[k] {
			resp[k] = v
		}
	}
	b := apperr.BodyFor(ue, apperr.RequestID(w.c))
	resp["success"] = false
	resp["message"] = b.Message
	resp["error"] = b.Error
	out, err := json.Marshal(resp)
	if err != nil {
		return []byte(`{"success":false,"message":"Something went wrong while processing your request. Please try again shortly."}`)
	}
	return out
}

func (w *standardWriter) addSuccessMessage(body []byte) []byte {
	msg, ok := usererr.SuccessMessage(w.c.Request.Method, w.c.FullPath())
	if !ok || len(body) == 0 {
		return body
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body
	}
	if s, ok := obj["success"]; ok && string(s) == "false" {
		return body
	}
	m, _ := json.Marshal(msg)
	obj["message"] = m
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// NoRoute answers unknown paths with the standard envelope. Register it with
// engine.NoRoute: gin's built-in 404 writes plain text past every middleware.
func NoRoute(c *gin.Context) {
	apperr.WriteError(c, usererr.WithMessage(usererr.CodeNotFound,
		"This page or action is not available.", fmt.Errorf("no route for %s request", c.Request.Method)), http.StatusNotFound)
}

// ── Admin diagnostics ─────────────────────────────────────────────────────────

// ErrorReport serves the in-memory failure summary to platform admins. It
// contains codes, routes, counts and request IDs only.
func ErrorReport(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": errmonitor.Default.Snapshot()})
}
