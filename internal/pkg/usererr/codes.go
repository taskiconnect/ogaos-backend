// Package usererr is the single source of truth for what OgaOS users are told
// when something goes wrong.
//
// Two layers are kept strictly apart:
//
//   - The internal cause (SQL errors, provider responses, stack traces) is kept
//     on the error for logging only. It is never serialised.
//   - The user-facing part is a stable Code, a plain-language Message, optional
//     per-field messages, and a suggested Action for the frontend.
//
// The package depends only on the standard library so that every rule in it
// can be unit tested in isolation.
package usererr

import (
	"net/http"
	"strings"
)

// Code is a stable, machine-readable identifier the frontend can switch on.
// Codes are part of the public API contract: add new ones, never rename.
type Code string

const (
	// Input
	CodeInvalidRequest   Code = "INVALID_REQUEST"   // body missing or malformed
	CodeValidationFailed Code = "VALIDATION_FAILED" // one or more fields need correcting
	CodeRequestTooLarge  Code = "REQUEST_TOO_LARGE"

	// Records
	CodeNotFound         Code = "NOT_FOUND"
	CodeDuplicateRecord  Code = "DUPLICATE_RECORD"
	CodeConflict         Code = "CONFLICT" // record is in a state that blocks the action
	CodeAlreadyProcessed Code = "ALREADY_PROCESSED"
	CodeRequestKeyReused Code = "REQUEST_KEY_REUSED"

	// Authentication and accounts
	CodeInvalidCredentials     Code = "INVALID_CREDENTIALS"
	CodeAuthRequired           Code = "AUTH_REQUIRED"
	CodeSessionExpired         Code = "SESSION_EXPIRED"
	CodeEmailNotVerified       Code = "EMAIL_NOT_VERIFIED"
	CodeAccountUnavailable     Code = "ACCOUNT_UNAVAILABLE"
	CodeAccountSetupIncomplete Code = "ACCOUNT_SETUP_INCOMPLETE"
	CodeVerificationRequired   Code = "VERIFICATION_REQUIRED"
	CodeCodeInvalid            Code = "VERIFICATION_CODE_INVALID"
	CodeCodeExpired            Code = "VERIFICATION_CODE_EXPIRED"
	CodeTooManyAttempts        Code = "TOO_MANY_ATTEMPTS"
	CodeRateLimited            Code = "RATE_LIMITED"

	// Permissions and packages
	CodePermissionDenied    Code = "PERMISSION_DENIED"
	CodeFeatureNotInPlan    Code = "FEATURE_NOT_IN_PLAN"
	CodePlanLimitReached    Code = "PLAN_LIMIT_REACHED"
	CodeSubscriptionExpired Code = "SUBSCRIPTION_EXPIRED"
	CodeFeatureSuspended    Code = "FEATURE_SUSPENDED"
	CodeFeatureComingSoon   Code = "FEATURE_COMING_SOON"

	// Payments
	CodePaymentPending   Code = "PAYMENT_PENDING"
	CodePaymentFailed    Code = "PAYMENT_FAILED"
	CodePaymentReceived  Code = "PAYMENT_RECEIVED_PROCESSING" // money confirmed, our follow-up step pending
	CodeCouponInvalid    Code = "COUPON_INVALID"
	CodeBankAccountError Code = "BANK_ACCOUNT_UNVERIFIED"

	// Inventory
	CodeOutOfStock        Code = "OUT_OF_STOCK"
	CodeInsufficientStock Code = "INSUFFICIENT_STOCK"

	// Files
	CodeUploadFailed Code = "UPLOAD_FAILED"
	CodeInvalidFile  Code = "INVALID_FILE"
	CodeFileTooLarge Code = "FILE_TOO_LARGE"

	// Availability
	CodeServiceUnavailable  Code = "SERVICE_UNAVAILABLE"  // our database or infrastructure
	CodeProviderUnavailable Code = "PROVIDER_UNAVAILABLE" // Paystack, Flutterwave, ImageKit, email
	CodeOutcomeUnknown      Code = "OUTCOME_UNKNOWN"      // may have succeeded: verify before retrying
	CodeTimeout             Code = "TIMEOUT"
	CodeRequestCancelled    Code = "REQUEST_CANCELLED"
	CodeInternal            Code = "INTERNAL_ERROR"

	// Produced only by the frontend (no response was received), listed here so
	// the whole vocabulary lives in one place.
	CodeNetworkUnavailable Code = "NETWORK_UNAVAILABLE"
)

// Category groups codes for monitoring dashboards and alert routing.
type Category string

const (
	CatValidation Category = "validation"
	CatAuth       Category = "authentication"
	CatPermission Category = "permission"
	CatEntitle    Category = "entitlement"
	CatNotFound   Category = "not_found"
	CatConflict   Category = "conflict"
	CatPayment    Category = "payment"
	CatInventory  Category = "inventory"
	CatUpload     Category = "upload"
	CatRateLimit  Category = "rate_limit"
	CatProvider   Category = "third_party"
	CatDatabase   Category = "database"
	CatInternal   Category = "internal"
	CatNetwork    Category = "network"
)

// Severity drives the log level and alerting.
type Severity string

const (
	SevInfo     Severity = "info"     // expected user mistakes
	SevWarning  Severity = "warning"  // security-relevant or worth watching
	SevError    Severity = "error"    // our fault, needs fixing
	SevCritical Severity = "critical" // money, data integrity or availability at risk
)

// Action tells the frontend which UI pattern fits. It is a hint, not a rule.
type Action string

const (
	ActionFixFields      Action = "fix_fields"      // inline validation
	ActionRetry          Action = "retry"           // show a retry button
	ActionSignIn         Action = "sign_in"         // send to the sign-in page
	ActionUpgrade        Action = "upgrade"         // show the package upgrade prompt
	ActionWait           Action = "wait"            // check status later; do not resubmit
	ActionRefresh        Action = "refresh"         // reload the record and try again
	ActionContactSupport Action = "contact_support" // show the request reference
	ActionNone           Action = "none"            // toast only
)

// Definition is the default behaviour for a Code.
type Definition struct {
	Status    int
	Category  Category
	Severity  Severity
	Action    Action
	Retryable bool
	Message   string
}

var definitions = map[Code]Definition{
	CodeInvalidRequest:   {400, CatValidation, SevInfo, ActionFixFields, false, "Please check the information entered and try again."},
	CodeValidationFailed: {400, CatValidation, SevInfo, ActionFixFields, false, "Please check the information entered and correct the highlighted fields."},
	CodeRequestTooLarge:  {413, CatValidation, SevInfo, ActionNone, false, "What you sent is too large. Please reduce its size and try again."},

	CodeNotFound:         {404, CatNotFound, SevInfo, ActionRefresh, false, "We could not find what you were looking for. It may have been removed."},
	CodeDuplicateRecord:  {409, CatConflict, SevInfo, ActionNone, false, "This record already exists. Please check and try again."},
	CodeConflict:         {409, CatConflict, SevInfo, ActionRefresh, false, "This could not be completed because the record has changed. Please refresh and try again."},
	CodeAlreadyProcessed: {409, CatConflict, SevInfo, ActionRefresh, false, "This request has already been completed. Please refresh to see the latest information."},
	CodeRequestKeyReused: {409, CatConflict, SevWarning, ActionRefresh, false, "This request could not be completed. Please refresh the page and try again."},

	CodeInvalidCredentials:     {401, CatAuth, SevWarning, ActionFixFields, false, "The email or password you entered is incorrect."},
	CodeAuthRequired:           {401, CatAuth, SevInfo, ActionSignIn, false, "Please sign in to continue."},
	CodeSessionExpired:         {401, CatAuth, SevInfo, ActionSignIn, false, "Your session has expired. Please sign in again."},
	CodeEmailNotVerified:       {401, CatAuth, SevInfo, ActionNone, false, "Please verify your email address. Check your inbox for the verification link."},
	CodeAccountUnavailable:     {403, CatAuth, SevWarning, ActionContactSupport, false, "Your account is not active. Please contact your business owner or OgaOS support."},
	CodeAccountSetupIncomplete: {401, CatAuth, SevInfo, ActionNone, false, "Your account setup is not complete. Please use the setup link sent to your email."},
	CodeVerificationRequired:   {403, CatAuth, SevInfo, ActionNone, false, "Please complete the verification step to continue."},
	CodeCodeInvalid:            {400, CatAuth, SevWarning, ActionFixFields, false, "The verification code you entered is incorrect. Please check and try again."},
	CodeCodeExpired:            {400, CatAuth, SevInfo, ActionNone, false, "This verification code has expired. Please request a new one."},
	CodeTooManyAttempts:        {429, CatRateLimit, SevWarning, ActionWait, false, "Too many attempts. Please wait a few minutes and try again."},
	CodeRateLimited:            {429, CatRateLimit, SevWarning, ActionWait, true, "You are doing that too often. Please wait a moment and try again."},

	CodePermissionDenied:    {403, CatPermission, SevWarning, ActionNone, false, "You do not have permission to perform this action."},
	CodeFeatureNotInPlan:    {402, CatEntitle, SevInfo, ActionUpgrade, false, "This feature is not available on your current package."},
	CodePlanLimitReached:    {402, CatEntitle, SevInfo, ActionUpgrade, false, "You have reached the limit for your current package. Upgrade your package to add more."},
	CodeSubscriptionExpired: {402, CatEntitle, SevInfo, ActionUpgrade, false, "Your subscription has expired. Renew your package to continue using this feature."},
	CodeFeatureSuspended:    {403, CatEntitle, SevWarning, ActionContactSupport, false, "This feature has been paused on your account. Please contact OgaOS support."},
	CodeFeatureComingSoon:   {403, CatEntitle, SevInfo, ActionNone, false, "This feature is coming soon. We will let you know when it is ready."},

	CodePaymentPending:   {409, CatPayment, SevInfo, ActionWait, false, "Your payment is being confirmed. Please wait before trying again."},
	CodePaymentFailed:    {402, CatPayment, SevInfo, ActionNone, false, "We could not complete your payment. Please check your payment details or try another method."},
	CodePaymentReceived:  {503, CatPayment, SevCritical, ActionWait, true, "Your payment was received and we are finishing your request. You do not need to pay again. Please check back in a few minutes."},
	CodeCouponInvalid:    {400, CatPayment, SevInfo, ActionFixFields, false, "This coupon code is not valid or has expired."},
	CodeBankAccountError: {400, CatPayment, SevInfo, ActionFixFields, false, "We could not verify this bank account. Please check the account number and bank, then try again."},

	CodeOutOfStock:        {409, CatInventory, SevInfo, ActionNone, false, "This product is currently out of stock."},
	CodeInsufficientStock: {409, CatInventory, SevInfo, ActionFixFields, false, "There is not enough stock for this quantity. Reduce the quantity or update the stock level."},

	CodeUploadFailed: {502, CatUpload, SevError, ActionRetry, true, "We could not upload your file. Please try again."},
	CodeInvalidFile:  {400, CatUpload, SevInfo, ActionFixFields, false, "This file type is not supported. Please choose a different file."},
	CodeFileTooLarge: {413, CatUpload, SevInfo, ActionFixFields, false, "This file is too large. Please choose a smaller file."},

	CodeServiceUnavailable:  {503, CatDatabase, SevCritical, ActionRetry, true, "We are temporarily unable to process your request. Please try again shortly."},
	CodeProviderUnavailable: {502, CatProvider, SevError, ActionRetry, true, "One of our service partners is not responding right now. Please try again shortly."},
	CodeOutcomeUnknown:      {503, CatInternal, SevCritical, ActionRetry, true, "We could not confirm that this was saved. Please try again. It will not be recorded twice."},
	CodeTimeout:             {504, CatInternal, SevError, ActionRetry, true, "This is taking longer than expected. Please try again shortly."},
	CodeRequestCancelled:    {408, CatNetwork, SevInfo, ActionRetry, true, "The request was interrupted. Please try again."},
	CodeInternal:            {500, CatInternal, SevError, ActionRetry, true, "Something went wrong while processing your request. Please try again shortly."},

	CodeNetworkUnavailable: {0, CatNetwork, SevInfo, ActionRetry, true, "Unable to connect. Please check your internet connection and try again."},
}

// Lookup returns the definition for code, falling back to CodeInternal.
func Lookup(code Code) Definition {
	if d, ok := definitions[code]; ok {
		return d
	}
	return definitions[CodeInternal]
}

// Codes lists every defined code (used by tests and documentation).
func Codes() []Code {
	out := make([]Code, 0, len(definitions))
	for c := range definitions {
		out = append(out, c)
	}
	return out
}

// Error is a user-safe error. Error() returns the user message, so even code
// that carelessly prints err.Error() into a response cannot leak the cause.
type Error struct {
	Code      Code
	Message   string
	Fields    map[string]string
	Status    int
	Retryable bool
	Action    Action
	Provider  string // third-party name, for monitoring only
	Detail    string // extra internal context, for logs only
	cause     error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.cause }

// Cause returns the internal error (may be nil). Log it; never send it.
func (e *Error) Cause() error { return e.cause }

func (e *Error) Category() Category { return Lookup(e.Code).Category }
func (e *Error) Severity() Severity { return Lookup(e.Code).Severity }

// New builds an error with the code's default message.
func New(code Code, cause error) *Error {
	d := Lookup(code)
	return &Error{
		Code:      code,
		Message:   d.Message,
		Status:    d.Status,
		Retryable: d.Retryable,
		Action:    d.Action,
		cause:     cause,
	}
}

// WithMessage builds an error with a specific user-facing message. The message
// must be written for business owners: plain words, no field names.
func WithMessage(code Code, message string, cause error) *Error {
	e := New(code, cause)
	if strings.TrimSpace(message) != "" {
		e.Message = message
	}
	return e
}

// Field builds a validation error for a single field.
func Field(field, message string, cause error) *Error {
	e := New(CodeValidationFailed, cause)
	e.Fields = map[string]string{field: message}
	e.Message = message
	return e
}

// Provider wraps a third-party failure, recording which partner failed.
func Provider(provider string, cause error) *Error {
	e := New(CodeProviderUnavailable, cause)
	e.Provider = provider
	return e
}

// WithStatus returns a copy with a different HTTP status.
func (e *Error) WithStatus(status int) *Error {
	cp := *e
	if status >= 400 && status <= 599 {
		cp.Status = status
	}
	return &cp
}

// WithCause returns a copy with the internal cause set.
func (e *Error) WithCause(cause error) *Error {
	cp := *e
	cp.cause = cause
	return &cp
}

// WithDetail returns a copy carrying extra internal context for logs.
func (e *Error) WithDetail(detail string) *Error {
	cp := *e
	cp.Detail = detail
	return &cp
}

// fallbackCodeForStatus picks a code when nothing more specific is known.
func fallbackCodeForStatus(status int) Code {
	switch {
	case status == http.StatusBadRequest, status == http.StatusUnprocessableEntity:
		return CodeInvalidRequest
	case status == http.StatusUnauthorized:
		return CodeSessionExpired
	case status == http.StatusPaymentRequired:
		return CodeFeatureNotInPlan
	case status == http.StatusForbidden:
		return CodePermissionDenied
	case status == http.StatusNotFound:
		return CodeNotFound
	case status == http.StatusMethodNotAllowed:
		return CodeNotFound
	case status == http.StatusRequestTimeout:
		return CodeRequestCancelled
	case status == http.StatusConflict:
		return CodeConflict
	case status == http.StatusRequestEntityTooLarge:
		return CodeRequestTooLarge
	case status == http.StatusTooManyRequests:
		return CodeRateLimited
	case status == http.StatusBadGateway:
		return CodeProviderUnavailable
	case status == http.StatusServiceUnavailable:
		return CodeServiceUnavailable
	case status == http.StatusGatewayTimeout:
		return CodeTimeout
	case status >= 400 && status < 500:
		return CodeInvalidRequest
	default:
		return CodeInternal
	}
}
