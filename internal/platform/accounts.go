package platform

import (
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"ogaos-backend/internal/domain/models"
	"ogaos-backend/internal/pkg/crypto"
	"strings"
)

var retainedTables = []string{"sales", "invoices", "debts", "payments", "ledger_entries", "expenses", "digital_orders", "pending_subscriptions", "payout_account_verifications", "coupon_redemptions"}

func retention(db *gorm.DB, id uuid.UUID) (map[string]int64, error) {
	counts := map[string]int64{}
	for _, table := range retainedTables {
		var n int64
		if err := db.Table(table).Where("business_id=?", id).Count(&n).Error; err != nil {
			return nil, err
		}
		counts[table] = n
	}
	return counts, nil
}
func registerAccounts(db *gorm.DB, admin *gin.RouterGroup) {
	admin.GET("/businesses/:id/deletion-preview", func(c *gin.Context) {
		if c.GetString("role") != "platform_super_admin" {
			c.JSON(403, gin.H{"message": "Super administrator required"})
			return
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"message": "Invalid ID"})
			return
		}
		var b models.Business
		if db.First(&b, "id=?", id).Error != nil {
			c.JSON(404, gin.H{"message": "Business not found"})
			return
		}
		counts, err := retention(db, id)
		if err != nil {
			c.JSON(503, gin.H{"message": "Preview unavailable"})
			return
		}
		allowed := b.Status == "closed"
		for _, n := range counts {
			if n > 0 {
				allowed = false
			}
		}
		c.JSON(200, gin.H{"data": gin.H{"name": b.Name, "status": b.Status, "records": counts, "can_delete": allowed}})
	})
	action := func(c *gin.Context) {
		if c.GetString("role") != "platform_super_admin" {
			c.JSON(403, gin.H{"message": "Super administrator required"})
			return
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			c.JSON(400, gin.H{"message": "Invalid ID"})
			return
		}
		var req struct {
			Password string `json:"password"`
			Reason   string `json:"reason"`
			Status   string `json:"status"`
			Name     string `json:"name"`
		}
		if c.ShouldBindJSON(&req) != nil || len(req.Password) > 256 || len(strings.TrimSpace(req.Reason)) < 10 || len(req.Reason) > 1000 {
			c.JSON(400, gin.H{"message": "Password and a reason of 10–1000 characters are required"})
			return
		}
		var a models.PlatformAdmin
		if db.First(&a, "id=? AND is_active=true", c.MustGet("admin_id")).Error != nil {
			c.JSON(401, gin.H{"message": "Account unavailable"})
			return
		}
		ok, err := crypto.VerifyPassword(req.Password, a.PasswordHash)
		if err != nil || !ok {
			c.JSON(403, gin.H{"message": "Password confirmation failed"})
			return
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT id FROM businesses WHERE id=? FOR UPDATE", id).Error; err != nil {
				return err
			}
			var b models.Business
			if err := tx.First(&b, "id=?", id).Error; err != nil {
				return err
			}
			verb := "status:" + req.Status
			if c.Request.Method == "DELETE" {
				verb = "delete"
				if b.Status != "closed" || req.Name != b.Name {
					return errors.New("Close the account and type its exact name first")
				}
				counts, err := retention(tx, id)
				if err != nil {
					return err
				}
				for _, n := range counts {
					if n > 0 {
						return errors.New("Financial records must be retained; keep this account closed")
					}
				}
				if err := tx.Delete(&b).Error; err != nil {
					return errors.New("Related records prevent deletion; keep this account closed")
				}
			} else {
				if req.Status != "active" && req.Status != "suspended" && req.Status != "closed" {
					return errors.New("Invalid account status")
				}
				updates := map[string]interface{}{"status": req.Status}
				if req.Status != "active" {
					updates["is_profile_public"] = false
				}
				if err := tx.Model(&b).Updates(updates).Error; err != nil {
					return err
				}
			}
			return tx.Exec("INSERT INTO platform_audit_events(admin_id,business_id,action,reason) VALUES(?,?,?,?)", a.ID, id, verb, req.Reason).Error
		})
		if err != nil {
			c.JSON(409, gin.H{"message": "Account action could not be completed. Check the deletion preview and account status."})
			return
		}
		c.JSON(200, gin.H{"success": true})
	}
	admin.PATCH("/businesses/:id/status", action)
	admin.DELETE("/businesses/:id", action)
}
