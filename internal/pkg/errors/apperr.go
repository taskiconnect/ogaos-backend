// internal/pkg/errors/apperr.go
//
// HTTP side of OgaOS error handling. The vocabulary (codes, messages,
// classification rules) lives in internal/pkg/usererr; this package turns any
// error into the standard JSON error response, logs the internal cause with the
// request ID, and records it for monitoring.
//
// Services may return:
//
//	usererr.New(usererr.CodeInsufficientStock, err)    // preferred for new code
//	apperr.New(apperr.CodeNotFound, "sale not found")  // still supported
//	any other error                                    // classified safely
//
// Handlers respond with one call:
//
//	apperr.Respond(c, nil, err)      // or response.Err(c, err)
package apperr

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"ogaos-backend/internal/pkg/errmonitor"
	"ogaos-backend/internal/pkg/usererr"
)

// ── Legacy kinds (kept so existing services keep compiling) ──────────────────

type Code int

const (
	CodeBadRequest   Code = iota // 400
	CodeUnauthorized             // 401
	CodeForbidden                // 403
	CodeNotFound                 // 404
	CodeConflict                 // 409
	CodeInternal                 // 500
)

// AppError carries a message the developer intended to be public. It is
// still passed through the catalogue so wording stays consistent.
type AppError struct {
	Code    Code
	Message string
	cause   error
}

func (e *AppError) Error() string { return e.Message }
func (e *AppError) Unwrap() error { return e.cause }

func New(code Code, msg string, cause ...error) *AppError {
	ae := &AppError{Code: code, Message: msg}
	if len(cause) > 0 {
		ae.cause = cause[0]
	}
	return ae
}

func Wrap(code Code, msg string, cause error) *AppError {
	return &AppError{Code: code, Message: msg, cause: cause}
}

var (
	ErrInvalidCredentials = New(CodeUnauthorized, "invalid email or password")
	ErrInvalidToken       = New(CodeUnauthorized, "invalid or expired token")
	ErrAccountDeactivated = New(CodeForbidden, "your account has been deactivated")
	ErrForbidden          = New(CodeForbidden, "you do not have permission to perform this action")
	ErrNotFound           = New(CodeNotFound, "resource not found")
	ErrConflict           = New(CodeConflict, "resource already exists")
	ErrInternal           = New(CodeInternal, "something went wrong, please try again")
)

func httpStatus(code Code) int {
	switch code {
	case CodeBadRequest:
		return http.StatusBadRequest
	case CodeUnauthorized:
		return http.StatusUnauthorized
	case CodeForbidden:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

// ── Normalisation ─────────────────────────────────────────────────────────────

// Normalize converts any error into a user-safe error. statusHint is the
// status the caller intended (0 if none); specific knowledge always wins.
func Normalize(err error, statusHint int) *usererr.Error {
	if err == nil {
		return usererr.New(usererr.CodeInternal, errors.New("nil error passed to error response"))
	}

	var ue *usererr.Error
	if errors.As(err, &ue) {
		return ue
	}

	var ae *AppError
	if errors.As(err, &ae) {
		// An internal wrapper says nothing useful to the user; its cause
		// might (database down, timeout, duplicate), so classify that.
		if ae.Code == CodeInternal && ae.cause != nil {
			return Normalize(ae.cause, http.StatusInternalServerError)
		}
		cause := ae.cause
		if cause == nil {
			cause = err
		}
		return usererr.Authored(ae.Message, httpStatus(ae.Code), cause)
	}

	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		fields := make(map[string]string, len(ve))
		for _, fe := range ve {
			name := fieldPath(fe)
			fields[name] = usererr.TagMessage(name, fe.Tag(), fe.Param(), kindOf(fe.Kind()))
		}
		return usererr.Validation(fields, err)
	}

	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		return usererr.New(usererr.CodeInvalidRequest, err)
	}
	var ute *json.UnmarshalTypeError
	if errors.As(err, &ute) {
		name := ute.Field
		if name == "" {
			return usererr.New(usererr.CodeInvalidRequest, err)
		}
		return usererr.Field(name, usererr.Label(name)+" is not in the right format.", err)
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return usererr.New(usererr.CodeRequestTooLarge, err)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return usererr.WithMessage(usererr.CodeInvalidRequest, "Please fill in the required information and try again.", err)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return usererr.New(usererr.CodeNotFound, err)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return usererr.FromSQLState(pgErr.Code, pgErr.ConstraintName, err)
	}
	return usererr.Classify(err, statusHint)
}

func fieldPath(fe validator.FieldError) string {
	// Namespace is "Struct.items[0].quantity" when the json tag name func is
	// registered; drop the struct name so the frontend gets a field path.
	ns := fe.Namespace()
	if i := strings.Index(ns, "."); i >= 0 {
		return ns[i+1:]
	}
	return fe.Field()
}

func kindOf(k reflect.Kind) string {
	switch k {
	case reflect.String, reflect.Slice, reflect.Array, reflect.Map:
		return "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number"
	}
	return ""
}

// SetupValidator makes binding errors report JSON field names
// (phone_number, not PhoneNumber). Call once at start-up.
func SetupValidator() {
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		v.RegisterTagNameFunc(func(f reflect.StructField) string {
			for _, tag := range []string{"json", "form"} {
				name := strings.SplitN(f.Tag.Get(tag), ",", 2)[0]
				if name == "-" {
					return ""
				}
				if name != "" {
					return name
				}
			}
			return f.Name
		})
	}
}

// ── Request context ───────────────────────────────────────────────────────────

const (
	CtxRequestID  = "request_id"
	CtxNormalized = "ogaos.error_normalized"
)

// RequestID returns the correlation ID for the request ("" outside a request).
func RequestID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return c.GetString(CtxRequestID)
}

// Logger returns a logger carrying the request's correlation fields.
// IDs only: never names, emails, phone numbers or request bodies.
func Logger(c *gin.Context) *slog.Logger {
	l := slog.Default()
	if c == nil {
		return l
	}
	args := []any{"request_id", RequestID(c)}
	if c.Request != nil {
		args = append(args, "method", c.Request.Method, "route", routeOf(c))
	}
	for _, k := range []string{"business_id", "user_id", "admin_id"} {
		if v, ok := c.Get(k); ok {
			args = append(args, k, v)
		}
	}
	return l.With(args...)
}

func routeOf(c *gin.Context) string {
	if r := c.FullPath(); r != "" {
		return r
	}
	return "unmatched"
}

// ── Writing responses ─────────────────────────────────────────────────────────

// Body is the error envelope every endpoint returns.
//
//	{
//	  "success": false,
//	  "message": "Plain-language message",            // kept for older clients
//	  "error": {
//	    "code": "VALIDATION_FAILED",
//	    "message": "Plain-language message",
//	    "fields": {"email": "Enter a valid email address."},
//	    "action": "fix_fields",
//	    "retryable": false,
//	    "request_id": "c0a8..."
//	  }
//	}
type Body struct {
	Success bool      `json:"success"`
	Message string    `json:"message"`
	Error   ErrorBody `json:"error"`
}

type ErrorBody struct {
	Code      usererr.Code      `json:"code"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
	Action    usererr.Action    `json:"action"`
	Retryable bool              `json:"retryable"`
	RequestID string            `json:"request_id,omitempty"`
}

// BodyFor builds the envelope for a normalised error.
func BodyFor(ue *usererr.Error, requestID string) Body {
	return Body{
		Success: false,
		Message: ue.Message,
		Error: ErrorBody{
			Code: ue.Code, Message: ue.Message, Fields: ue.Fields, Action: ue.Action,
			Retryable: ue.Retryable, RequestID: requestID,
		},
	}
}

// WriteError normalises err, logs and records it, and aborts the request with
// the standard envelope. Extra keys (for example "upgrade_required") may be
// merged into the top level for backwards compatibility.
func WriteError(c *gin.Context, err error, statusHint int, extra ...map[string]any) {
	ue := Normalize(err, statusHint)
	Report(c, ue, err)

	if ue.Status == http.StatusTooManyRequests || ue.Status == http.StatusServiceUnavailable {
		if c.Writer.Header().Get("Retry-After") == "" {
			c.Header("Retry-After", "30")
		}
	}
	c.Set(CtxNormalized, true)

	body := BodyFor(ue, RequestID(c))
	if len(extra) == 0 {
		c.AbortWithStatusJSON(ue.Status, body)
		return
	}
	merged := map[string]any{"success": false, "message": body.Message, "error": body.Error}
	for _, m := range extra {
		for k, v := range m {
			if k != "success" && k != "message" && k != "error" {
				merged[k] = v
			}
		}
	}
	c.AbortWithStatusJSON(ue.Status, merged)
}

// Report logs the internal detail at a level matching the severity and feeds
// the monitor. It never logs request bodies.
func Report(c *gin.Context, ue *usererr.Error, original error) {
	internal := ""
	if cause := ue.Cause(); cause != nil {
		internal = cause.Error()
	} else if original != nil && original != error(ue) {
		internal = original.Error()
	}

	attrs := []any{
		"status", ue.Status,
		"code", string(ue.Code),
		"category", string(ue.Category()),
		"severity", string(ue.Severity()),
		"user_message", ue.Message,
	}
	if internal != "" {
		attrs = append(attrs, "internal_error", usererr.Redact(internal))
	}
	if ue.Detail != "" {
		attrs = append(attrs, "detail", ue.Detail)
	}
	if ue.Provider != "" {
		attrs = append(attrs, "provider", ue.Provider)
	}

	log := Logger(c)
	switch ue.Severity() {
	case usererr.SevCritical, usererr.SevError:
		log.Error("request failed", attrs...)
	case usererr.SevWarning:
		log.Warn("request rejected", attrs...)
	default:
		log.Info("request rejected", attrs...)
	}

	ev := errmonitor.Event{
		Code: string(ue.Code), Category: string(ue.Category()), Severity: string(ue.Severity()),
		Status: ue.Status, Provider: ue.Provider, RequestID: RequestID(c),
	}
	if c != nil && c.Request != nil {
		ev.Method, ev.Route = c.Request.Method, routeOf(c)
	}
	errmonitor.Default.Record(ev)
}

// Respond is the original helper, kept for existing handlers. The logger
// argument is ignored; the request-scoped logger is always used.
func Respond(c *gin.Context, _ *slog.Logger, err error) {
	WriteError(c, err, 0)
}
