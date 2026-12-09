package middleware

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"ogaos-backend/internal/api/response"
	apperr "ogaos-backend/internal/pkg/errors"
	"ogaos-backend/internal/pkg/usererr"
)

func newTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	apperr.SetupValidator()
	r := gin.New()
	r.Use(RequestID(), ResponseStandards(), AccessLog())
	r.NoRoute(NoRoute)
	return r
}

type envelope struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Error   struct {
		Code      string            `json:"code"`
		Message   string            `json:"message"`
		Fields    map[string]string `json:"fields"`
		Action    string            `json:"action"`
		Retryable bool              `json:"retryable"`
		RequestID string            `json:"request_id"`
	} `json:"error"`
	UpgradeRequired bool `json:"upgrade_required"`
}

func do(t *testing.T, r *gin.Engine, method, path, body string) (*httptest.ResponseRecorder, envelope) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var env envelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return w, env
}

var leakMarkers = []string{"pq:", "SQLSTATE", "relation", "paystack:", "Key: '", "json:", "goroutine", "panic", "nil pointer"}

func assertNoLeak(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	for _, m := range leakMarkers {
		if strings.Contains(w.Body.String(), m) {
			t.Fatalf("response leaked %q: %s", m, w.Body.String())
		}
	}
}

func TestLegacyRawErrorIsRewritten(t *testing.T) {
	r := newTestRouter()
	r.GET("/legacy", func(c *gin.Context) {
		c.JSON(500, gin.H{"success": false, "message": `pq: relation "salez" does not exist`, "debug": "secret"})
	})
	w, env := do(t, r, "GET", "/legacy", "")
	assertNoLeak(t, w)
	if w.Code != 500 || env.Error.Code != string(usererr.CodeInternal) || env.Error.RequestID == "" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("unknown keys must be dropped")
	}
	if w.Header().Get("X-Request-ID") != env.Error.RequestID {
		t.Fatal("request ID header and body must match")
	}
}

func TestPanicBecomesStandardError(t *testing.T) {
	r := newTestRouter()
	r.GET("/boom", func(c *gin.Context) { var m map[string]int; m["x"] = 1 })
	w, env := do(t, r, "GET", "/boom", "")
	assertNoLeak(t, w)
	if w.Code != 500 || env.Error.Code != string(usererr.CodeInternal) || !env.Error.Retryable {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestBindingErrorsBecomeFieldMessages(t *testing.T) {
	r := newTestRouter()
	r.POST("/customers", func(c *gin.Context) {
		var req struct {
			FirstName   string `json:"first_name" binding:"required"`
			Email       string `json:"email" binding:"omitempty,email"`
			PhoneNumber string `json:"phone_number" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BadRequestErr(c, err)
			return
		}
		response.Created(c, req)
	})
	w, env := do(t, r, "POST", "/customers", `{"email":"nope"}`)
	assertNoLeak(t, w)
	if env.Error.Code != string(usererr.CodeValidationFailed) {
		t.Fatalf("code %s", env.Error.Code)
	}
	want := map[string]string{
		"first_name":   "First name is required.",
		"email":        "Enter a valid email address.",
		"phone_number": "Phone number is required.",
	}
	for k, v := range want {
		if env.Error.Fields[k] != v {
			t.Fatalf("field %s = %q, want %q (all: %v)", k, env.Error.Fields[k], v, env.Error.Fields)
		}
	}

	w, env = do(t, r, "POST", "/customers", `{"first_name":`)
	assertNoLeak(t, w)
	if env.Error.Code != string(usererr.CodeInvalidRequest) {
		t.Fatalf("malformed JSON code %s", env.Error.Code)
	}
}

func TestSuccessMessageAdded(t *testing.T) {
	r := newTestRouter()
	r.POST("/api/v1/sales", func(c *gin.Context) { response.Created(c, gin.H{"id": "s1"}) })
	w, env := do(t, r, "POST", "/api/v1/sales", `{}`)
	if w.Code != 201 || env.Message != "Sale recorded successfully." || !strings.Contains(w.Body.String(), `"id":"s1"`) {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestPlanGateKeepsUpgradeFlag(t *testing.T) {
	r := newTestRouter()
	r.GET("/recruit", func(c *gin.Context) {
		c.AbortWithStatusJSON(402, gin.H{"upgrade_required": true, "feature": "recruitment", "message": "feature not available on plan"})
	})
	w, env := do(t, r, "GET", "/recruit", "")
	if w.Code != 402 || env.Error.Code != string(usererr.CodeFeatureNotInPlan) || !env.UpgradeRequired || env.Error.Action != "upgrade" {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if env.Message != "This feature is not available on your current package." {
		t.Fatalf("message %q", env.Message)
	}
}

func TestUnknownRouteAndBareStatus(t *testing.T) {
	r := newTestRouter()
	r.GET("/bare", func(c *gin.Context) { c.AbortWithStatus(http.StatusForbidden) })
	w, env := do(t, r, "GET", "/nowhere", "")
	if w.Code != 404 || env.Error.Code != string(usererr.CodeNotFound) {
		t.Fatalf("no route: %d %s", w.Code, w.Body.String())
	}
	w, env = do(t, r, "GET", "/bare", "")
	if w.Code != 403 || env.Error.Code != string(usererr.CodePermissionDenied) {
		t.Fatalf("bare status: %d %s", w.Code, w.Body.String())
	}
}

func TestNonJSONSuccessPassesThrough(t *testing.T) {
	r := newTestRouter()
	r.GET("/pdf", func(c *gin.Context) { c.Data(200, "application/pdf", []byte("%PDF-1.4")) })
	w, _ := do(t, r, "GET", "/pdf", "")
	if w.Code != 200 || w.Body.String() != "%PDF-1.4" || w.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("pdf altered: %d %q", w.Code, w.Body.String())
	}
}

func TestStandardErrorIsNotRewrittenTwice(t *testing.T) {
	r := newTestRouter()
	r.GET("/stock", func(c *gin.Context) {
		response.Err(c, usererr.New(usererr.CodeOutOfStock, errors.New("product 42 has 0 units")))
	})
	w, env := do(t, r, "GET", "/stock", "")
	if w.Code != 409 || env.Error.Code != string(usererr.CodeOutOfStock) || env.Message != "This product is currently out of stock." {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "42") {
		t.Fatal("internal detail leaked")
	}
}

func TestProviderFailureIsSafe(t *testing.T) {
	r := newTestRouter()
	r.POST("/pay", func(c *gin.Context) {
		response.InternalErr(c, errors.New(`paystack: POST /transaction/initialize returned 401: {"message":"Invalid key"}`))
	})
	w, env := do(t, r, "POST", "/pay", "")
	assertNoLeak(t, w)
	if env.Error.Code != string(usererr.CodeProviderUnavailable) || !env.Error.Retryable {
		t.Fatalf("got %s", w.Body.String())
	}
}
