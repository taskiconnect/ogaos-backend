// Package quicksale serves the shortcuts on the quick "Sell" screen: the
// products this business sells most, and its recent customers with their last
// order so a repeat sale is one tap.
package quicksale

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/api/middleware"
	"ogaos-backend/internal/api/response"
	"ogaos-backend/internal/pkg/requestdb"
	"ogaos-backend/internal/pkg/usererr"
)

type Handler struct{ db *gorm.DB }

func NewHandler(db *gorm.DB) *Handler { return &Handler{db: db} }

type Product struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Price          int64     `json:"price"` // kobo
	ImageURL       *string   `json:"image_url"`
	Type           string    `json:"type"`
	TrackInventory bool      `json:"track_inventory"`
	StockQuantity  int64     `json:"stock_quantity"`
	TimesSold      int64     `json:"times_sold"`
}

type Item struct {
	ProductID   *uuid.UUID `json:"product_id"`
	ProductName string     `json:"product_name"`
	UnitPrice   int64      `json:"unit_price"` // current price when the product still exists
	Quantity    int64      `json:"quantity"`
}

type Customer struct {
	ID          uuid.UUID `json:"id"`
	FirstName   string    `json:"first_name"`
	LastName    string    `json:"last_name"`
	PhoneNumber *string   `json:"phone_number"`
	LastSaleAt  time.Time `json:"last_sale_at"`
	LastItems   []Item    `json:"last_items"`
}

// GET /api/v1/sales/shortcuts
func (h *Handler) Shortcuts(c *gin.Context) {
	bidV, _ := c.Get(middleware.ContextKeyBusinessID)
	bid, _ := bidV.(uuid.UUID)
	db := requestdb.Get(c, h.db).WithContext(c.Request.Context())
	since := time.Now().UTC().AddDate(0, 0, -30)

	products := []Product{}
	if err := db.Raw(`
		SELECT p.id, p.name, p.price, p.image_url, p.type, p.track_inventory, p.stock_quantity,
		       count(*) AS times_sold
		  FROM sale_items si
		  JOIN sales sa   ON sa.id = si.sale_id
		  JOIN products p ON p.id = si.product_id AND p.business_id = sa.business_id
		 WHERE sa.business_id = ? AND sa.created_at >= ? AND sa.status <> 'cancelled' AND p.is_active
		 GROUP BY p.id
		 ORDER BY times_sold DESC, max(sa.created_at) DESC
		 LIMIT 8`, bid, since).Scan(&products).Error; err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}

	var recent []struct {
		CustomerID  uuid.UUID
		SaleID      uuid.UUID
		CreatedAt   time.Time
		FirstName   string
		LastName    string
		PhoneNumber *string
	}
	if err := db.Raw(`
		SELECT l.customer_id, l.sale_id, l.created_at, c.first_name, c.last_name, c.phone_number
		  FROM (SELECT DISTINCT ON (customer_id) customer_id, id AS sale_id, created_at
		          FROM sales
		         WHERE business_id = ? AND customer_id IS NOT NULL AND status <> 'cancelled' AND created_at >= ?
		         ORDER BY customer_id, created_at DESC) l
		  JOIN customers c ON c.id = l.customer_id AND c.business_id = ? AND c.is_active
		 ORDER BY l.created_at DESC
		 LIMIT 8`, bid, time.Now().UTC().AddDate(0, 0, -90), bid).Scan(&recent).Error; err != nil {
		response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
		return
	}

	customers := make([]Customer, 0, len(recent))
	if len(recent) > 0 {
		saleIDs := make([]uuid.UUID, len(recent))
		for i, r := range recent {
			saleIDs[i] = r.SaleID
		}
		// Last order of each customer, at today's prices. Items whose product
		// has since been removed are left out.
		var items []struct {
			SaleID      uuid.UUID
			ProductID   *uuid.UUID
			ProductName string
			UnitPrice   int64
			Quantity    int64
		}
		if err := db.Raw(`
			SELECT si.sale_id, si.product_id, coalesce(p.name, si.product_name) AS product_name,
			       coalesce(p.price, si.unit_price) AS unit_price, si.quantity
			  FROM sale_items si
			  LEFT JOIN products p ON p.id = si.product_id AND p.business_id = ?
			 WHERE si.sale_id IN ? AND (si.product_id IS NULL OR p.is_active)
			 ORDER BY si.created_at`, bid, saleIDs).Scan(&items).Error; err != nil {
			response.Err(c, usererr.New(usererr.CodeServiceUnavailable, err))
			return
		}
		bySale := map[uuid.UUID][]Item{}
		for _, it := range items {
			bySale[it.SaleID] = append(bySale[it.SaleID], Item{
				ProductID: it.ProductID, ProductName: it.ProductName, UnitPrice: it.UnitPrice, Quantity: it.Quantity,
			})
		}
		for _, r := range recent {
			last := bySale[r.SaleID]
			if last == nil {
				last = []Item{}
			}
			customers = append(customers, Customer{
				ID: r.CustomerID, FirstName: r.FirstName, LastName: r.LastName, PhoneNumber: r.PhoneNumber,
				LastSaleAt: r.CreatedAt, LastItems: last,
			})
		}
	}

	response.OK(c, gin.H{"products": products, "customers": customers})
}
