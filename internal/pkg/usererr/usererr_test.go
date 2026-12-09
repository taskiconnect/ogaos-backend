package usererr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type fakePgErr struct{ state string }

func (e fakePgErr) Error() string {
	return "ERROR: duplicate key value violates unique constraint \"users_email_key\" (SQLSTATE " + e.state + ")"
}
func (e fakePgErr) SQLState() string { return e.state }

// Every message a user can see must be free of engineering language.
func assertSafe(t *testing.T, e *Error) {
	t.Helper()
	if e == nil {
		t.Fatal("nil error")
	}
	if e.Message == "" {
		t.Fatalf("empty message for code %s", e.Code)
	}
	if LooksTechnical(e.Message) {
		t.Fatalf("technical message leaked: %q (code %s)", e.Message, e.Code)
	}
	for f, m := range e.Fields {
		if LooksTechnical(m) {
			t.Fatalf("technical field message leaked for %s: %q", f, m)
		}
	}
	if e.Status < 400 || e.Status > 599 {
		t.Fatalf("bad status %d for %s", e.Status, e.Code)
	}
}

func TestAllDefaultMessagesAreSafe(t *testing.T) {
	for _, c := range Codes() {
		d := Lookup(c)
		if LooksTechnical(d.Message) {
			t.Errorf("%s default message looks technical: %q", c, d.Message)
		}
		if !strings.HasSuffix(d.Message, ".") {
			t.Errorf("%s default message should be a full sentence: %q", c, d.Message)
		}
	}
}

func TestCatalogueMessagesAreSafe(t *testing.T) {
	for key, en := range catalogue {
		if key != normalise(key) {
			t.Errorf("catalogue key is not normalised: %q", key)
		}
		if _, ok := definitions[en.code]; !ok {
			t.Errorf("catalogue key %q uses undefined code %s", key, en.code)
		}
		e := ClassifyMessage(key, 400, nil)
		assertSafe(t, e)
	}
}

func TestSpecTable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		hint int
		code Code
		msg  string
	}{
		{"server error", errors.New("runtime error: invalid memory address or nil pointer dereference"), 500, CodeInternal, "Something went wrong while processing your request. Please try again shortly."},
		{"invalid login", errors.New("invalid email or password"), 401, CodeInvalidCredentials, "The email or password you entered is incorrect."},
		{"expired session", errors.New("invalid or expired token"), 401, CodeSessionExpired, "Your session has expired. Please sign in again."},
		{"duplicate", fakePgErr{"23505"}, 500, CodeDuplicateRecord, ""},
		{"permission", errors.New("you do not have permission to perform this action"), 403, CodePermissionDenied, "You do not have permission to perform this action."},
		{"subscription expired", errors.New("Your subscription has expired. Please renew."), 402, CodeSubscriptionExpired, "Your subscription has expired. Renew your package to continue using this feature."},
		{"payment pending", errors.New("payment has not been completed yet"), 402, CodePaymentPending, "Your payment is being confirmed. Please wait before trying again."},
		{"payment failed", errors.New("payment not successful"), 402, CodePaymentFailed, "We could not complete your payment. Please check your payment details or try another method."},
		{"out of stock", errors.New("Insufficient stock"), 400, CodeInsufficientStock, ""},
		{"db unavailable", errors.New("failed to connect to `host=db user=ogaos`: dial tcp 10.0.0.3:5432: connect: connection refused"), 500, CodeServiceUnavailable, "We are temporarily unable to process your request. Please try again shortly."},
		{"upload", errors.New("logo upload failed: imagekit: POST /upload returned 500"), 500, CodeUploadFailed, "We could not upload your file. Please try again."},
		{"timeout", fmt.Errorf("query: %w", context.DeadlineExceeded), 500, CodeTimeout, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := Classify(tc.err, tc.hint)
			assertSafe(t, e)
			if e.Code != tc.code {
				t.Fatalf("code = %s, want %s (msg %q)", e.Code, tc.code, e.Message)
			}
			if tc.msg != "" && e.Message != tc.msg {
				t.Fatalf("message = %q, want %q", e.Message, tc.msg)
			}
			if e.Cause() == nil {
				t.Fatal("internal cause must be kept for logging")
			}
		})
	}
}

func TestRawEngineeringErrorsNeverLeak(t *testing.T) {
	raw := []string{
		`ERROR: relation "salez" does not exist (SQLSTATE 42P01)`,
		`pq: syntax error at or near "FROM"`,
		`paystack: POST /transaction/initialize returned 401: {"status":false,"message":"Invalid key"}`,
		`json: cannot unmarshal string into Go struct field CreateRequest.amount of type int64`,
		`invalid character '}' looking for beginning of object key string`,
		`dial tcp: lookup api.paystack.co: no such host`,
		`open /app/uploads/x.pdf: no such file or directory`,
		`could not generate invoice number: ERROR: deadlock detected`,
		`sql: no rows in result set`,
		`Key: 'RegisterRequest.PhoneNumber' Error:Field validation for 'PhoneNumber' failed on the 'required' tag`,
		`unexpected EOF`,
		`token has invalid claims: token is expired`,
	}
	for _, r := range raw {
		for _, hint := range []int{0, 400, 404, 500} {
			e := ClassifyMessage(r, hint, nil)
			assertSafe(t, e)
			if strings.Contains(e.Message, r) {
				t.Fatalf("raw text echoed for %q", r)
			}
		}
	}
}

func TestValidatorStringBecomesFieldErrors(t *testing.T) {
	raw := "Key: 'RegisterRequest.PhoneNumber' Error:Field validation for 'PhoneNumber' failed on the 'required' tag\n" +
		"Key: 'RegisterRequest.Email' Error:Field validation for 'Email' failed on the 'email' tag"
	e := ClassifyMessage(raw, 400, nil)
	if e.Code != CodeValidationFailed {
		t.Fatalf("code = %s", e.Code)
	}
	if e.Fields["phone_number"] != "Phone number is required." {
		t.Fatalf("phone field = %q", e.Fields["phone_number"])
	}
	if e.Fields["email"] != "Enter a valid email address." {
		t.Fatalf("email field = %q", e.Fields["email"])
	}
	if e.Message != Lookup(CodeValidationFailed).Message {
		t.Fatalf("multi-field headline should be generic, got %q", e.Message)
	}
}

func TestUncataloguedSafeMessagePassesThroughPolished(t *testing.T) {
	e := ClassifyMessage("cannot archive a store that still has products", 400, nil)
	if e.Message != "Cannot archive a store that still has products." {
		t.Fatalf("got %q", e.Message)
	}
	if e.Detail != "uncatalogued_error_message" {
		t.Fatal("uncatalogued messages must be flagged for the catalogue")
	}
	// The same text on a 5xx is never shown.
	if ClassifyMessage("cannot archive a store that still has products", 500, nil).Code != CodeInternal {
		t.Fatal("5xx must use the generic message")
	}
}

func TestGenericShapes(t *testing.T) {
	if e := ClassifyMessage("warehouse not found", 404, nil); e.Message != "We could not find this warehouse. It may have been removed." {
		t.Fatalf("not found shape: %q", e.Message)
	}
	if e := ClassifyMessage("bank_name is required", 400, nil); e.Fields["bank_name"] == "" {
		t.Fatalf("required shape: %+v", e)
	}
	if e := ClassifyMessage("please wait until 10:04 before requesting another otp", 400, nil); e.Code != CodeTooManyAttempts {
		t.Fatalf("otp wait: %s", e.Code)
	}
}

func TestSQLStates(t *testing.T) {
	if e := FromSQLState("23505", "sales_sale_number_key", nil); e.Code != CodeAlreadyProcessed {
		t.Fatalf("sale number: %s", e.Code)
	}
	if e := FromSQLState("23505", "idx_users_email", nil); e.Fields["email"] == "" || e.Code != CodeDuplicateRecord {
		t.Fatalf("email dup: %+v", e)
	}
	if e := FromSQLState("40P01", "", nil); !e.Retryable {
		t.Fatal("deadlock should be retryable")
	}
	if e := FromSQLState("08006", "", nil); e.Code != CodeServiceUnavailable {
		t.Fatalf("connection: %s", e.Code)
	}
	if e := Classify(fakePgErr{"42P01"}, 400); e.Code != CodeInternal {
		t.Fatalf("undefined table must be internal, got %s", e.Code)
	}
}

func TestAuthored(t *testing.T) {
	e := Authored("sale is already fully paid", 409, nil)
	if e.Code != CodeAlreadyProcessed || e.Status != 409 {
		t.Fatalf("%+v", e)
	}
	e = Authored("customer must have a phone_number", 400, nil)
	assertSafe(t, e)
	if strings.Contains(e.Message, "phone_number") {
		t.Fatal("snake_case leaked")
	}
}

func TestErrorStringIsTheUserMessage(t *testing.T) {
	e := WithMessage(CodeInternal, "", errors.New("pq: secret details"))
	if strings.Contains(e.Error(), "pq") {
		t.Fatal("Error() must never expose the cause")
	}
	if !errors.Is(e, e.Cause()) && e.Unwrap() == nil {
		t.Fatal("cause must be unwrappable for logging")
	}
}

func TestRedact(t *testing.T) {
	in := `user ada.obi@example.com phone 08031234567 Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.abcdefghijk key sk_live_abc123 password=hunter2 acct 0123456789`
	out := Redact(in)
	for _, secret := range []string{"ada.obi@", "08031234567", "eyJhbGci", "sk_live_abc123", "hunter2", "0123456789"} {
		if strings.Contains(out, secret) {
			t.Fatalf("redaction missed %q in %q", secret, out)
		}
	}
	if !strings.Contains(out, "a***@example.com") || !strings.Contains(out, "4567") {
		t.Fatalf("redaction removed too much context: %q", out)
	}
}

func TestSuccessMessages(t *testing.T) {
	m, ok := SuccessMessage("POST", "/api/v1/sales")
	if !ok || m != "Sale recorded successfully." {
		t.Fatalf("got %q", m)
	}
	for k, v := range successMessages {
		if LooksTechnical(v) || !strings.HasSuffix(v, ".") {
			t.Errorf("success message for %s is not plain: %q", k, v)
		}
	}
}

func TestJSONName(t *testing.T) {
	for in, want := range map[string]string{"PhoneNumber": "phone_number", "Email": "email", "CustomerID": "customer_id", "bank_code": "bank_code"} {
		if got := jsonName(in); got != want {
			t.Errorf("jsonName(%q) = %q, want %q", in, got, want)
		}
	}
}
