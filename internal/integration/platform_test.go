// Tests require a disposable database with migrations 000001–000023 applied.
package integration

import (
	"bytes"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"log/slog"
	"net/http/httptest"
	dh "ogaos-backend/internal/api/handlers/debt"
	sh "ogaos-backend/internal/api/handlers/sale"
	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/domain/models"
	"ogaos-backend/internal/pkg/crypto"
	"ogaos-backend/internal/platform"
	ds "ogaos-backend/internal/service/debt"
	ss "ogaos-backend/internal/service/sale"
	"os"
	"testing"
	"time"
)

func TestFinancialAndMessagingFlows(t *testing.T) {
	url := os.Getenv("OGAOS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set OGAOS_TEST_DATABASE_URL to a disposable test database")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: url, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	u := models.User{ID: uuid.New(), FirstName: "Test", LastName: "Owner", Email: uuid.NewString() + "@example.invalid", PhoneNumber: uuid.NewString()[:16], PasswordHash: "unused", IsActive: true}
	must(db.Create(&u).Error)
	b := models.Business{ID: uuid.New(), Name: "Integration fixture", Slug: uuid.NewString(), Category: "Retail", Status: "active"}
	must(db.Create(&b).Error)
	must(db.Create(&models.BusinessUser{BusinessID: b.ID, UserID: u.ID, Role: "owner", IsActive: true}).Error)
	customer := models.Customer{BusinessID: b.ID, FirstName: "Test", LastName: "Customer", IsActive: true}
	must(db.Create(&customer).Error)
	product := models.Product{BusinessID: b.ID, Name: "Test item", TrackInventory: true, StockQuantity: 10, IsActive: true}
	must(db.Create(&product).Error)
	expired := time.Now().UTC().Add(-24 * time.Hour)
	must(db.Create(&models.Subscription{BusinessID: b.ID, Plan: "growth", Status: "active", CurrentPeriodEnd: &expired}).Error)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery())
	user := r.Group("/api/v1")
	user.Use(func(c *gin.Context) {
		c.Set("user_id", u.ID)
		c.Set("business_id", b.ID)
		c.Set("role", "owner")
		c.Next()
	}, middleware.ActiveAccount(db, false), middleware.DurableWrites(db))
	sale := sh.NewHandler(ss.NewService(db, nil), slog.Default())
	debt := dh.NewHandler(ds.NewService(db))
	user.POST("/sales", sale.Create)
	user.POST("/sales/:id/payment", sale.RecordPayment)
	user.POST("/debts/:id/payment", debt.RecordPayment)
	user.GET("/paid-test", middleware.SubscriptionGuard(db, "invoices"), func(c *gin.Context) { c.Status(200) })
	a := models.PlatformAdmin{ID: uuid.New(), Email: uuid.NewString() + "@example.invalid", FirstName: "Test", LastName: "Admin", Role: "super_admin", IsActive: true, PasswordHash: "unused"}
	must(db.Create(&a).Error)
	admin := r.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) { c.Set("admin_id", a.ID); c.Set("role", "platform_super_admin"); c.Next() }, middleware.DurableWrites(db))
	platform.Register(db, user, admin)
	call := func(method, path, key string, body any) *httptest.ResponseRecorder {
		t.Helper()
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("X-Idempotency-Key", key)
		}
		out := httptest.NewRecorder()
		r.ServeHTTP(out, req)
		return out
	}
	input := map[string]any{"customer_id": customer.ID, "payment_method": "cash", "amount_paid": 200, "items": []map[string]any{{"product_id": product.ID, "product_name": "Test item", "unit_price": 1000, "quantity": 2}}}
	key := uuid.NewString()
	out := call("POST", "/api/v1/sales", key, input)
	if out.Code != 201 {
		t.Fatalf("Sale: %d %s", out.Code, out.Body)
	}
	replay := call("POST", "/api/v1/sales", key, input)
	if replay.Code != 201 || replay.Body.String() != out.Body.String() {
		t.Fatalf("Replay mismatch: %d %s", replay.Code, replay.Body)
	}
	input["amount_paid"] = 300
	if c := call("POST", "/api/v1/sales", key, input); c.Code != 409 {
		t.Fatalf("Expected conflict got %d", c.Code)
	}
	var saved models.Sale
	must(db.Where("business_id=?", b.ID).First(&saved).Error)
	var d models.Debt
	must(db.Where("sale_id=?", saved.ID).First(&d).Error)
	payKey := uuid.NewString()
	pay := call("POST", "/api/v1/debts/"+d.ID.String()+"/payment", payKey, map[string]any{"amount": 800})
	if pay.Code != 200 {
		t.Fatalf("Debt pay: %d %s", pay.Code, pay.Body)
	}
	replay = call("POST", "/api/v1/debts/"+d.ID.String()+"/payment", payKey, map[string]any{"amount": 800})
	if replay.Body.String() != pay.Body.String() {
		t.Fatal("Payment replay mismatch")
	}
	must(db.First(&saved, "id=?", saved.ID).Error)
	must(db.First(&d, "id=?", d.ID).Error)
	must(db.First(&customer, "id=?", customer.ID).Error)
	must(db.First(&product, "id=?", product.ID).Error)
	if saved.BalanceDue != 1000 || d.AmountDue != 1000 || customer.OutstandingDebt != 1000 || product.StockQuantity != 8 {
		t.Fatalf("Balances diverged: sale=%d debt=%d customer=%d stock=%d", saved.BalanceDue, d.AmountDue, customer.OutstandingDebt, product.StockQuantity)
	}
	if c := call("POST", "/api/v1/debts/"+d.ID.String()+"/payment", uuid.NewString(), map[string]any{"amount": 1001}); c.Code < 400 {
		t.Fatal("Overpayment accepted")
	}
	if c := call("POST", "/api/v1/sales", "", input); c.Code != 400 {
		t.Fatal("Missing key accepted")
	}
	if c := call("GET", "/api/v1/paid-test", "", nil); c.Code != 402 {
		t.Fatalf("Expired entitlement accepted: %d", c.Code)
	}
	must(platform.Daily(db))
	must(platform.Daily(db))
	var n int64
	must(db.Table("email_outbox").Where("recipient=?", u.Email).Count(&n).Error)
	if n != 1 {
		t.Fatalf("Daily notifications=%d", n)
	}
	msg := map[string]any{"subject": "Hello", "document": platform.Document{{Kind: "paragraph", Runs: []platform.Run{{Text: "Welcome", Bold: true}}}}, "user_ids": []uuid.UUID{u.ID, u.ID}, "email": true}
	preview := call("POST", "/api/v1/admin/messages/preview", uuid.NewString(), msg)
	if preview.Code != 200 {
		t.Fatalf("Preview: %s", preview.Body)
	}
	var pv struct {
		Data struct {
			Count        int
			Confirmation string
		}
	}
	must(json.Unmarshal(preview.Body.Bytes(), &pv))
	if pv.Data.Count != 1 {
		t.Fatal("Duplicate recipients")
	}
	msg["confirmation"] = pv.Data.Confirmation
	sendKey := uuid.NewString()
	sent := call("POST", "/api/v1/admin/messages", sendKey, msg)
	if sent.Code != 201 {
		t.Fatalf("Send: %d %s", sent.Code, sent.Body)
	}
	again := call("POST", "/api/v1/admin/messages", sendKey, msg)
	if sent.Body.String() != again.Body.String() {
		t.Fatal("Message replay mismatch")
	}
	inbox := call("GET", "/api/v1/messages", "", nil)
	if inbox.Code != 200 || !bytes.Contains(inbox.Body.Bytes(), []byte("Welcome")) {
		t.Fatalf("Inbox: %d %s", inbox.Code, inbox.Body)
	}
	// A failed stock check must roll back the sale, sequence, and all financial effects.
	input["items"] = []map[string]any{{"product_id": product.ID, "product_name": "Test item", "unit_price": 1000, "quantity": 999}}
	before := int64(0)
	must(db.Model(&models.Sale{}).Where("business_id=?", b.ID).Count(&before).Error)
	if c := call("POST", "/api/v1/sales", uuid.NewString(), input); c.Code < 400 {
		t.Fatal("Insufficient stock accepted")
	}
	var after int64
	must(db.Model(&models.Sale{}).Where("business_id=?", b.ID).Count(&after).Error)
	if before != after {
		t.Fatal("Failed sale was committed")
	}
	r.GET("/limited", middleware.SharedLimit(db, "test-limit", 2, time.Minute), func(c *gin.Context) { c.Status(200) })
	call("GET", "/limited", "", nil)
	call("GET", "/limited", "", nil)
	if c := call("GET", "/limited", "", nil); c.Code != 429 || c.Header().Get("Retry-After") == "" {
		t.Fatal("Rate limit failed")
	}
	hash, err := crypto.HashPassword("test-only-admin-password")
	must(err)
	must(db.Model(&a).Update("password_hash", hash).Error)
	accountBody := map[string]any{"password": "test-only-admin-password", "reason": "Integration test account closure", "status": "closed", "name": b.Name}
	if c := call("PATCH", "/api/v1/admin/businesses/"+b.ID.String()+"/status", "", accountBody); c.Code != 200 {
		t.Fatalf("Close: %d %s", c.Code, c.Body)
	}
	if c := call("DELETE", "/api/v1/admin/businesses/"+b.ID.String(), "", accountBody); c.Code != 409 {
		t.Fatal("Financial retention bypassed")
	}
	empty := models.Business{ID: uuid.New(), Name: "Empty test", Slug: uuid.NewString(), Category: "Retail", Status: "closed"}
	must(db.Create(&empty).Error)
	accountBody["name"] = empty.Name
	if c := call("DELETE", "/api/v1/admin/businesses/"+empty.ID.String(), "", accountBody); c.Code != 200 {
		t.Fatalf("Delete empty: %d %s", c.Code, c.Body)
	}
	must(db.Model(&b).Update("status", "suspended").Error)
	if c := call("GET", "/api/v1/messages", "", nil); c.Code != 401 {
		t.Fatal("Suspension did not block access")
	}
}
