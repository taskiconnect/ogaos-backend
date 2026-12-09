package usererr

import (
	"context"
	"errors"
	"net"
	"regexp"
	"strings"
	"unicode"
)

// Classify turns any error into a user-safe *Error.
//
// statusHint is the HTTP status the caller would otherwise have used (0 if
// unknown). It is only used when nothing more specific is recognised.
//
// Order of precedence:
//  1. An existing *Error is returned unchanged.
//  2. SQL errors (anything exposing SQLState()).
//  3. Timeouts, cancellations and connection failures.
//  4. The message catalogue and pattern rules.
//  5. A safe-looking message on a 4xx response is polished and passed through
//     (and logged as uncatalogued). Anything else gets the generic message for
//     the status. 5xx responses never pass a raw message through.
func Classify(err error, statusHint int) *Error {
	if err == nil {
		return New(fallbackCodeForStatus(statusHint), nil)
	}

	var ue *Error
	if errors.As(err, &ue) {
		return ue
	}

	if s, ok := sqlState(err); ok {
		return FromSQLState(s, "", err)
	}

	if e := classifyTransport(err); e != nil {
		return e
	}

	return ClassifyMessage(err.Error(), statusHint, err)
}

// ClassifyMessage classifies a bare message (for example one found in a
// response body written by legacy code). cause may be nil.
func ClassifyMessage(raw string, statusHint int, cause error) *Error {
	if cause == nil && raw != "" {
		cause = errors.New(raw)
	}
	key := normalise(raw)

	if key != "" {
		if e, ok := fromCatalogue(key, cause); ok {
			return e
		}
		if e := fromPatterns(raw, key, cause); e != nil {
			return e
		}
	}

	// Server-side failures never echo their message.
	if statusHint >= 500 {
		return New(fallbackCodeForStatus(statusHint), cause)
	}

	if key != "" && !LooksTechnical(raw) {
		code := fallbackCodeForStatus(statusHint)
		if statusHint == 0 {
			code = CodeInvalidRequest
		}
		e := WithMessage(code, Polish(raw), cause)
		e.Detail = "uncatalogued_error_message"
		return e
	}

	if statusHint == 0 {
		return New(CodeInternal, cause)
	}
	return New(fallbackCodeForStatus(statusHint), cause)
}

// Authored is used for messages a developer deliberately wrote as public
// (apperr.New). Catalogued messages are standardised; others are polished.
func Authored(raw string, status int, cause error) *Error {
	key := normalise(raw)
	if e, ok := fromCatalogue(key, cause); ok {
		return e.WithStatus(status)
	}
	if e := fromPatterns(raw, key, cause); e != nil {
		return e.WithStatus(status)
	}
	if status >= 500 || key == "" || LooksTechnical(raw) {
		return New(fallbackCodeForStatus(status), cause).WithStatus(status)
	}
	e := WithMessage(fallbackCodeForStatus(status), Polish(raw), cause).WithStatus(status)
	e.Detail = "uncatalogued_error_message"
	return e
}

func fromCatalogue(key string, cause error) (*Error, bool) {
	en, ok := catalogue[key]
	if !ok {
		return nil, false
	}
	e := WithMessage(en.code, en.msg, cause)
	if en.field != "" {
		e.Fields = map[string]string{en.field: e.Message}
	}
	return e, true
}

// ── Pattern rules ─────────────────────────────────────────────────────────────

var (
	// go-playground/validator: "Key: 'Req.Email' Error:Field validation for 'Email' failed on the 'email' tag"
	reValidator = regexp.MustCompile(`Key: '[^']*' Error:Field validation for '([^']+)' failed on the '([^']+)' tag`)
	// encoding/json type errors
	reJSONType = regexp.MustCompile(`json: cannot unmarshal \w+ into Go (?:struct field|value of type) (?:[\w.]+\.)?([\w.]+)`)
	// "<thing> not found"
	reNotFound = regexp.MustCompile(`^([a-z][a-z _-]{1,40}?) not found$`)
	// "<field> is required"
	reRequired = regexp.MustCompile(`^([a-z][a-z_ ]{1,40}?) (?:is|are) required$`)
	// "<field> must be positive"
	rePositive = regexp.MustCompile(`^([a-z][a-z_ ]{1,40}?) must be positive$`)
)

var providerPrefixes = map[string]string{
	"paystack":    "paystack",
	"flutterwave": "flutterwave",
	"imagekit":    "imagekit",
	"resend":      "email",
	"smtp":        "email",
	"sendgrid":    "email",
}

func fromPatterns(raw, key string, cause error) *Error {
	// Validation errors from request binding.
	if m := reValidator.FindAllStringSubmatch(raw, -1); len(m) > 0 {
		fields := map[string]string{}
		for _, g := range m {
			name := jsonName(g[1])
			fields[name] = TagMessage(name, g[2], "", "")
		}
		return Validation(fields, cause)
	}
	if m := reJSONType.FindStringSubmatch(raw); m != nil {
		parts := strings.Split(m[1], ".")
		name := jsonName(parts[len(parts)-1])
		return Validation(map[string]string{name: Label(name) + " is not in the right format."}, cause)
	}
	switch {
	case strings.HasPrefix(key, "invalid character"),
		strings.Contains(key, "unexpected end of json input"),
		strings.HasPrefix(key, "json:"),
		key == "eof", key == "unexpected eof":
		return New(CodeInvalidRequest, cause)
	case strings.Contains(key, "request body too large"):
		return New(CodeRequestTooLarge, cause)
	case strings.Contains(key, "multipart: nextpart") || strings.Contains(key, "no multipart boundary") ||
		strings.Contains(key, "http: no such file"):
		return WithMessage(CodeValidationFailed, "Please choose a file to upload.", cause)
	}

	// Third-party partners: never show their raw responses.
	for prefix, provider := range providerPrefixes {
		if strings.HasPrefix(key, prefix) {
			if strings.Contains(key, "upload") {
				e := New(CodeUploadFailed, cause)
				e.Provider = provider
				return e
			}
			return Provider(provider, cause)
		}
	}

	switch {
	case strings.Contains(key, "upload failed"):
		return New(CodeUploadFailed, cause)
	case strings.HasPrefix(key, "please wait until") && strings.Contains(key, "otp"):
		return WithMessage(CodeTooManyAttempts, "Please wait a moment before requesting another verification code.", cause)
	case strings.HasPrefix(key, "date must be"):
		return Field("date", "Enter a valid date.", cause)
	case strings.HasPrefix(key, "invalid radius"):
		return Field("radius_km", "Please choose a smaller distance.", cause)
	case strings.HasPrefix(key, "audience exceeds"):
		return WithMessage(CodeValidationFailed, "This audience is too large. Please choose a smaller group.", cause)
	case strings.Contains(key, "mismatch for order"):
		// Payment verification found a discrepancy: do not say "failed", it needs review.
		return WithMessage(CodePaymentPending, "We are reviewing this payment. Please contact support with your payment reference if you were charged.", cause)
	case strings.Contains(key, "could not generate") || strings.HasPrefix(key, "failed to generate") ||
		strings.HasPrefix(key, "rand.read") || strings.HasPrefix(key, "load business"):
		return New(CodeInternal, cause)
	}

	// Database text that reached us without the typed error.
	switch {
	case strings.Contains(key, "duplicate key value"):
		return New(CodeDuplicateRecord, cause)
	case strings.Contains(key, "violates foreign key constraint"):
		return WithMessage(CodeValidationFailed, "One of the selected items is no longer available. Please refresh and try again.", cause)
	case strings.Contains(key, "deadlock detected") || strings.Contains(key, "could not serialize access"):
		return WithMessage(CodeConflict, "Another change was being saved at the same time. Please try again.", cause).withRetry()
	case strings.Contains(key, "sqlstate") || strings.Contains(key, "pq:") || strings.Contains(key, "syntax error at or near") ||
		strings.Contains(key, "violates") || strings.HasPrefix(key, "error: relation") || strings.HasPrefix(key, "error: column"):
		return New(CodeInternal, cause)
	}

	// Simple English shapes services commonly use.
	if m := reNotFound.FindStringSubmatch(key); m != nil {
		thing := strings.TrimSpace(strings.ReplaceAll(m[1], "_", " "))
		return WithMessage(CodeNotFound, "We could not find this "+thing+". It may have been removed.", cause)
	}
	if m := reRequired.FindStringSubmatch(key); m != nil {
		name := jsonName(strings.ReplaceAll(strings.TrimSpace(m[1]), " ", "_"))
		return Field(name, Label(name)+" is required.", cause)
	}
	if m := rePositive.FindStringSubmatch(key); m != nil {
		name := jsonName(strings.ReplaceAll(strings.TrimSpace(m[1]), " ", "_"))
		return Field(name, Label(name)+" must be greater than zero.", cause)
	}
	return nil
}

func (e *Error) withRetry() *Error { e.Retryable = true; e.Action = ActionRetry; return e }

// Validation builds a field-level validation error. With one field, the
// headline message is that field's message so a toast is still specific.
func Validation(fields map[string]string, cause error) *Error {
	e := New(CodeValidationFailed, cause)
	e.Fields = fields
	if len(fields) == 1 {
		for _, m := range fields {
			e.Message = m
		}
	}
	return e
}

// ── Transport and infrastructure ──────────────────────────────────────────────

func classifyTransport(err error) *Error {
	if errors.Is(err, context.Canceled) {
		return New(CodeRequestCancelled, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return New(CodeTimeout, err)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return New(CodeTimeout, err)
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		return New(CodeServiceUnavailable, err)
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"connection refused", "connection reset", "broken pipe", "no such host",
		"too many clients", "the database system is", "server closed the connection",
		"failed to connect", "bad connection", "sql: database is closed", "i/o timeout",
	} {
		if strings.Contains(msg, marker) {
			if strings.HasPrefix(msg, "paystack") || strings.HasPrefix(msg, "flutterwave") || strings.HasPrefix(msg, "imagekit") {
				return nil // handled as a provider failure
			}
			return New(CodeServiceUnavailable, err)
		}
	}
	return nil
}

type sqlStater interface{ SQLState() string }

func sqlState(err error) (string, bool) {
	var s sqlStater
	if errors.As(err, &s) {
		return s.SQLState(), true
	}
	return "", false
}

// FromSQLState maps a PostgreSQL error code (and optional constraint name).
func FromSQLState(state, constraint string, cause error) *Error {
	c := strings.ToLower(constraint)
	switch state {
	case "23505": // unique_violation
		switch {
		case strings.Contains(c, "sale_number"):
			return WithMessage(CodeAlreadyProcessed, "This sale appears to have already been recorded. Please refresh and check your sales list.", cause)
		case strings.Contains(c, "idempotency"):
			return New(CodeAlreadyProcessed, cause)
		case strings.Contains(c, "invoice_number"):
			return WithMessage(CodeConflict, "Another invoice was created at the same time. Please try again.", cause).withRetry()
		case strings.Contains(c, "email"):
			return Field("email", "An account with this email address already exists.", cause).asCode(CodeDuplicateRecord)
		case strings.Contains(c, "phone"):
			return Field("phone_number", "An account with this phone number already exists.", cause).asCode(CodeDuplicateRecord)
		case strings.Contains(c, "barcode"):
			return Field("barcode", "Another product already uses this barcode.", cause).asCode(CodeDuplicateRecord)
		case strings.Contains(c, "sku"):
			return Field("sku", "Another product already uses this SKU.", cause).asCode(CodeDuplicateRecord)
		case strings.Contains(c, "slug"):
			return WithMessage(CodeDuplicateRecord, "This name or link is already taken. Please choose another.", cause)
		case strings.Contains(c, "code"):
			return Field("code", "This code is already in use. Please choose another.", cause).asCode(CodeDuplicateRecord)
		}
		return New(CodeDuplicateRecord, cause)
	case "23503": // foreign_key_violation
		return WithMessage(CodeValidationFailed, "One of the selected items is no longer available. Please refresh and try again.", cause)
	case "23502", "23514", "22P02", "22001", "22003", "22007", "22008":
		return New(CodeInvalidRequest, cause)
	case "40001", "40P01": // serialization failure, deadlock
		return WithMessage(CodeConflict, "Another change was being saved at the same time. Please try again.", cause).withRetry()
	case "57014": // query cancelled / statement timeout
		return New(CodeTimeout, cause)
	case "55P03": // lock not available
		return WithMessage(CodeConflict, "This record is being updated by someone else. Please try again in a moment.", cause).withRetry()
	}
	if strings.HasPrefix(state, "08") || strings.HasPrefix(state, "53") || strings.HasPrefix(state, "57P") {
		return New(CodeServiceUnavailable, cause)
	}
	return New(CodeInternal, cause)
}

func (e *Error) asCode(code Code) *Error {
	d := Lookup(code)
	e.Code, e.Status, e.Action, e.Retryable = code, d.Status, d.Action, d.Retryable
	return e
}

// ── Field labels and validator messages ───────────────────────────────────────

var labels = map[string]string{
	"email":            "Email address",
	"phone":            "Phone number",
	"phone_number":     "Phone number",
	"first_name":       "First name",
	"last_name":        "Last name",
	"password":         "Password",
	"business_name":    "Business name",
	"account_number":   "Account number",
	"bank_code":        "Bank",
	"unit_price":       "Price",
	"selling_price":    "Selling price",
	"cost_price":       "Cost price",
	"stock_quantity":   "Stock quantity",
	"period_months":    "Number of months",
	"plan":             "Package",
	"coupon_code":      "Coupon code",
	"customer_id":      "Customer",
	"product_id":       "Product",
	"store_id":         "Store",
	"invoice_id":       "Invoice",
	"due_date":         "Due date",
	"amount":           "Amount",
	"payment_method":   "Payment method",
	"otp":              "Verification code",
	"reference":        "Payment reference",
	"new_password":     "New password",
	"local_government": "Local government area",
}

// Label turns a field name into words a business owner understands.
func Label(field string) string {
	f := field
	if i := strings.LastIndex(f, "."); i >= 0 {
		f = f[i+1:]
	}
	if l, ok := labels[f]; ok {
		return l
	}
	f = strings.TrimSuffix(f, "_id")
	words := strings.ReplaceAll(f, "_", " ")
	if words == "" {
		return "This field"
	}
	r := []rune(words)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// TagMessage turns a validator tag into a sentence. kind is "string",
// "number" or "" when unknown.
func TagMessage(field, tag, param, kind string) string {
	l := Label(field)
	ll := strings.ToLower(l)
	switch tag {
	case "required", "required_if", "required_unless", "required_with", "required_without":
		return l + " is required."
	case "email":
		return "Enter a valid email address."
	case "e164":
		return "Enter a valid phone number."
	case "url", "http_url", "uri":
		return "Enter a valid web link (it should start with https)."
	case "uuid", "uuid4", "uuid_rfc4122":
		return "Choose a valid " + ll + "."
	case "oneof":
		return "Choose a valid option for " + ll + "."
	case "numeric", "number":
		return l + " must be a number."
	case "datetime":
		return "Enter a valid date."
	case "min":
		if param != "" && kind == "string" {
			return l + " must be at least " + param + " characters."
		}
		if param != "" && kind == "number" {
			return l + " must be at least " + param + "."
		}
		return l + " is too short or too small."
	case "max":
		if param != "" && kind == "string" {
			return l + " must be " + param + " characters or fewer."
		}
		if param != "" && kind == "number" {
			return l + " must be " + param + " or less."
		}
		return l + " is too long or too large."
	case "len":
		if param != "" {
			return l + " must be exactly " + param + " characters."
		}
		return l + " is not the right length."
	case "gt":
		if param == "0" || param == "" {
			return l + " must be greater than zero."
		}
		return l + " must be greater than " + param + "."
	case "gte":
		if param == "0" {
			return l + " cannot be negative."
		}
		return l + " must be at least " + param + "."
	case "lt", "lte":
		return l + " is too large."
	case "alphanum":
		return l + " can only contain letters and numbers."
	case "eqfield":
		return l + " does not match."
	}
	return l + " is not valid."
}

// jsonName converts a Go field name (PhoneNumber) to its JSON form
// (phone_number). Names that are already snake_case are returned unchanged.
func jsonName(s string) string {
	if strings.ContainsAny(s, "_") || strings.ToLower(s) == s {
		return s
	}
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]))) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ── Message hygiene ───────────────────────────────────────────────────────────

// Word markers match whole words only ("struct" must not match "instructions").
var reTechnicalWords = regexp.MustCompile(`(?i)\b(sql|sqlstate|pq|pgx|gorm|postgres|postgresql|redis|panic|goroutine|nil|stack|stacktrace|exception|json|struct|unmarshal|marshal|uuid|tcp|udp|dial|rpc|dns|tls|x509|eof|errno|syscall|constraint|relation|column|violates|bearer|jwt|claim|claims|header|payload|endpoint|func|null|int64|string|bool|localhost)\b`)

var technicalFragments = []string{
	"http://", "runtime error", "nil pointer", "0x", "%!", "<nil>", "{", "}", "[", "]", "\\", "\n",
	".go", "duplicate key", "deadline exceeded", "context canceled", "status code", "returned 4",
	"returned 5", "sk_live", "sk_test", "query param", "://",
}

var reSnake = regexp.MustCompile(`[a-z0-9]+_[a-z0-9_]+`)
var reCamelField = regexp.MustCompile(`[a-z]+[A-Z][a-zA-Z]+`)

// LooksTechnical reports whether a message reads like engineering output
// rather than something a business owner should see.
func LooksTechnical(msg string) bool {
	clean := strings.ReplaceAll(msg, "OgaOS", "Oga")
	m := strings.ToLower(clean)
	if len(m) > 180 {
		return true
	}
	for _, f := range technicalFragments {
		if strings.Contains(m, f) {
			return true
		}
	}
	if reTechnicalWords.MatchString(clean) || reSnake.MatchString(clean) || reCamelField.MatchString(clean) {
		return true
	}
	if strings.Contains(clean, ":") {
		// "prefix: cause" is the shape of a wrapped Go error.
		return true
	}
	return false
}

// Polish capitalises the first letter and ends the sentence with a full stop.
func Polish(msg string) string {
	s := strings.TrimSpace(msg)
	if s == "" {
		return s
	}
	s = strings.ReplaceAll(s, " — ", ". ")
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	s = string(r)
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "!") && !strings.HasSuffix(s, "?") {
		s += "."
	}
	return s
}

func normalise(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimRight(s, ".!")
	return s
}
