// internal/service/admin_business/service.go
package admin_business

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"ogaos-backend/internal/domain/models"
	"ogaos-backend/internal/entitlement"
	"ogaos-backend/internal/pkg/usererr"
	svcSubscription "ogaos-backend/internal/service/subscription"
)

type Service struct {
	db     *gorm.DB
	subSvc *svcSubscription.Service
}

func NewService(db *gorm.DB, subSvc *svcSubscription.Service) *Service {
	return &Service{db: db, subSvc: subSvc}
}

const (
	defaultLimit = 20
	maxLimit     = 100
)

// ─── DTOs ─────────────────────────────────────────────────────────────────────

type OwnerInfo struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	PhoneNumber string    `json:"phone_number"`
}

type StaffInfo struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	Role     string    `json:"role"`
	IsActive bool      `json:"is_active"`
	JoinedAt time.Time `json:"joined_at"`
}

type SubscriptionInfo struct {
	Plan               string     `json:"plan"`
	Status             string     `json:"status"`
	CurrentPeriodStart *time.Time `json:"current_period_start"`
	CurrentPeriodEnd   *time.Time `json:"current_period_end"`
	GracePeriodEndsAt  *time.Time `json:"grace_period_ends_at"`
	MaxStaff           int        `json:"max_staff"`
	MaxStores          int        `json:"max_stores"`
	MaxProducts        int        `json:"max_products"`
	MaxCustomers       int        `json:"max_customers"`
}

type BusinessListItem struct {
	models.Business
	Owner        *OwnerInfo        `json:"owner"`
	Subscription *SubscriptionInfo `json:"subscription"`
}

type BusinessDetail struct {
	models.Business
	Owner        *OwnerInfo        `json:"owner"`
	Staff        []StaffInfo       `json:"staff"`
	Subscription *SubscriptionInfo `json:"subscription"`
}

type ListFilters struct {
	Search             string
	Status             string
	IsVerified         *bool
	Plan               string
	SubscriptionStatus string
	Cursor             string
	Limit              int
}

// row is the flat scan target for the joined list query. Column aliases in the
// SELECT must match these field names (gorm snake_cases them automatically).
type row struct {
	models.Business
	OwnerUserID     *uuid.UUID
	OwnerFirstName  *string
	OwnerLastName   *string
	OwnerEmail      *string
	OwnerPhone      *string
	SubPlan         *string
	SubStatus       *string
	SubPeriodStart  *time.Time
	SubPeriodEnd    *time.Time
	SubGraceEndsAt  *time.Time
	SubMaxStaff     *int
	SubMaxStores    *int
	SubMaxProducts  *int
	SubMaxCustomers *int
}

func (r row) toListItem() BusinessListItem {
	item := BusinessListItem{Business: r.Business}
	if r.OwnerUserID != nil {
		item.Owner = &OwnerInfo{
			ID:          *r.OwnerUserID,
			Name:        strings.TrimSpace(deref(r.OwnerFirstName) + " " + deref(r.OwnerLastName)),
			Email:       deref(r.OwnerEmail),
			PhoneNumber: deref(r.OwnerPhone),
		}
	}
	if r.SubPlan != nil {
		item.Subscription = &SubscriptionInfo{
			Plan:               deref(r.SubPlan),
			Status:             deref(r.SubStatus),
			CurrentPeriodStart: r.SubPeriodStart,
			CurrentPeriodEnd:   r.SubPeriodEnd,
			GracePeriodEndsAt:  r.SubGraceEndsAt,
			MaxStaff:           derefInt(r.SubMaxStaff),
			MaxStores:          derefInt(r.SubMaxStores),
			MaxProducts:        derefInt(r.SubMaxProducts),
			MaxCustomers:       derefInt(r.SubMaxCustomers),
		}
	}
	return item
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefInt(i *int) int {
	if i == nil {
		return 0
	}
	return *i
}

// ─── List ─────────────────────────────────────────────────────────────────────

// List returns a cursor-paginated page of businesses with owner + subscription
// summary attached via SQL joins (so plan/status filters and pagination stay
// consistent — no post-fetch filtering that would break page sizing).
//
// Assumes at most one BusinessUser row with role='owner' per business; if that
// ever becomes untrue this join will start duplicating rows.
func (s *Service) List(f ListFilters) ([]BusinessListItem, string, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	q := s.db.Table("businesses").
		Select(`businesses.*,
			owner_user.id as owner_user_id,
			owner_user.first_name as owner_first_name,
			owner_user.last_name as owner_last_name,
			owner_user.email as owner_email,
			owner_user.phone_number as owner_phone,
			subscriptions.plan as sub_plan,
			subscriptions.status as sub_status,
			subscriptions.current_period_start as sub_period_start,
			subscriptions.current_period_end as sub_period_end,
			subscriptions.grace_period_ends_at as sub_grace_ends_at,
			subscriptions.max_staff as sub_max_staff,
			subscriptions.max_stores as sub_max_stores,
			subscriptions.max_products as sub_max_products,
			subscriptions.max_customers as sub_max_customers`).
		Joins(`LEFT JOIN business_users owner_bu ON owner_bu.business_id = businesses.id AND owner_bu.role = 'owner'`).
		Joins(`LEFT JOIN users owner_user ON owner_user.id = owner_bu.user_id`).
		Joins(`LEFT JOIN subscriptions ON subscriptions.business_id = businesses.id`)

	if f.Search != "" {
		like := "%" + strings.ToLower(f.Search) + "%"
		q = q.Where("LOWER(businesses.name) LIKE ? OR LOWER(businesses.slug) LIKE ? OR LOWER(owner_user.email) LIKE ?", like, like, like)
	}
	if f.Status != "" {
		q = q.Where("businesses.status = ?", f.Status)
	}
	if f.IsVerified != nil {
		q = q.Where("businesses.is_verified = ?", *f.IsVerified)
	}
	if f.Plan != "" {
		q = q.Where("subscriptions.plan = ?", f.Plan)
	}
	if f.SubscriptionStatus != "" {
		q = q.Where("subscriptions.status = ?", f.SubscriptionStatus)
	}
	if f.Cursor != "" {
		curTime, curID, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, "", err
		}
		q = q.Where("(businesses.created_at, businesses.id) < (?, ?)", curTime, curID)
	}

	var rows []row
	if err := q.Order("businesses.created_at DESC, businesses.id DESC").
		Limit(limit + 1).
		Scan(&rows).Error; err != nil {
		return nil, "", err
	}

	nextCursor := ""
	if len(rows) > limit {
		last := rows[limit-1]
		nextCursor = encodeCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}

	items := make([]BusinessListItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.toListItem())
	}
	return items, nextCursor, nil
}

// ─── Detail ───────────────────────────────────────────────────────────────────

func (s *Service) Get(businessID uuid.UUID) (*BusinessDetail, error) {
	var b models.Business
	if err := s.db.First(&b, businessID).Error; err != nil {
		return nil, errors.New("business not found")
	}

	var links []models.BusinessUser
	if err := s.db.Where("business_id = ?", businessID).Find(&links).Error; err != nil {
		return nil, err
	}

	userIDs := make([]uuid.UUID, 0, len(links))
	roleByUser := map[uuid.UUID]string{}
	activeByUser := map[uuid.UUID]bool{}
	joinedByUser := map[uuid.UUID]time.Time{}
	for _, l := range links {
		userIDs = append(userIDs, l.UserID)
		roleByUser[l.UserID] = l.Role
		activeByUser[l.UserID] = l.IsActive
		joinedByUser[l.UserID] = l.CreatedAt
	}

	var users []models.User
	if len(userIDs) > 0 {
		if err := s.db.Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, err
		}
	}

	detail := &BusinessDetail{Business: b}
	for _, u := range users {
		role := roleByUser[u.ID]
		if role == "owner" && detail.Owner == nil {
			detail.Owner = &OwnerInfo{
				ID:          u.ID,
				Name:        strings.TrimSpace(u.FirstName + " " + u.LastName),
				Email:       u.Email,
				PhoneNumber: u.PhoneNumber,
			}
			continue
		}
		detail.Staff = append(detail.Staff, StaffInfo{
			ID:       u.ID,
			Name:     strings.TrimSpace(u.FirstName + " " + u.LastName),
			Email:    u.Email,
			Role:     role,
			IsActive: activeByUser[u.ID],
			JoinedAt: joinedByUser[u.ID],
		})
	}

	if sub, err := s.subSvc.Get(businessID); err == nil {
		detail.Subscription = &SubscriptionInfo{
			Plan:               sub.Plan,
			Status:             sub.Status,
			CurrentPeriodStart: sub.CurrentPeriodStart,
			CurrentPeriodEnd:   sub.CurrentPeriodEnd,
			GracePeriodEndsAt:  sub.GracePeriodEndsAt,
			MaxStaff:           sub.MaxStaff,
			MaxStores:          sub.MaxStores,
			MaxProducts:        sub.MaxProducts,
			MaxCustomers:       sub.MaxCustomers,
		}
	}

	return detail, nil
}

// ─── Actions ──────────────────────────────────────────────────────────────────

// SetVerified marks a business as verified (or not). Verification is part of
// Pro and above, so only a business whose package includes it can be verified.
// Removing a badge is always allowed.
func (s *Service) SetVerified(actor entitlement.Actor, businessID uuid.UUID, verified bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT id FROM businesses WHERE id = ? FOR UPDATE", businessID).Error; err != nil {
			return err
		}
		if verified {
			e, err := entitlement.For(context.Background(), tx, businessID)
			if err != nil {
				return err
			}
			if !e.Has(entitlement.IdentityKYC) {
				return usererr.WithMessage(usererr.CodeFeatureNotInPlan,
					"This business's package does not include verification. It needs Pro or Premium before it can be verified.", nil)
			}
		}
		res := tx.Model(&models.Business{}).Where("id = ?", businessID).Update("is_verified", verified)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return usererr.WithMessage(usererr.CodeNotFound, "We could not find this business.", nil)
		}
		action := "verification_removed"
		if verified {
			action = "verification_granted"
		}
		return entitlement.Audit(tx, actor, &businessID, "", action, "Admin changed verification", nil,
			map[string]any{"is_verified": verified})
	})
}

// The subscription actions below run with their audit entry in one
// transaction, locking the business so two admins cannot race.

func (s *Service) CompSubscription(actor entitlement.Actor, businessID uuid.UUID, plan string, durationDays int, reason string) (*models.Subscription, error) {
	var out *models.Subscription
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT id FROM businesses WHERE id = ? FOR UPDATE", businessID).Error; err != nil {
			return err
		}
		before, _ := s.subSvc.WithDB(tx).Get(businessID)
		sub, err := s.subSvc.WithDB(tx).AdminComp(businessID, plan, durationDays)
		if err != nil {
			return err
		}
		out = sub
		return entitlement.Audit(tx, actor, &businessID, plan, "admin_comp", reasonOr(reason), before,
			map[string]any{"plan": plan, "duration_days": durationDays, "current_period_end": sub.CurrentPeriodEnd})
	})
	return out, err
}

func (s *Service) ExtendSubscription(actor entitlement.Actor, businessID uuid.UUID, days int, reason string) (*models.Subscription, error) {
	var out *models.Subscription
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT id FROM businesses WHERE id = ? FOR UPDATE", businessID).Error; err != nil {
			return err
		}
		before, _ := s.subSvc.WithDB(tx).Get(businessID)
		sub, err := s.subSvc.WithDB(tx).AdminExtend(businessID, days)
		if err != nil {
			return err
		}
		out = sub
		return entitlement.Audit(tx, actor, &businessID, sub.Plan, "admin_extend", reasonOr(reason), before,
			map[string]any{"days": days, "current_period_end": sub.CurrentPeriodEnd})
	})
	return out, err
}

func (s *Service) CancelSubscription(actor entitlement.Actor, businessID uuid.UUID, reason string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT id FROM businesses WHERE id = ? FOR UPDATE", businessID).Error; err != nil {
			return err
		}
		before, _ := s.subSvc.WithDB(tx).Get(businessID)
		if err := s.subSvc.WithDB(tx).Cancel(businessID, false); err != nil {
			return err
		}
		plan := ""
		if before != nil {
			plan = before.Plan
		}
		return entitlement.Audit(tx, actor, &businessID, plan, "admin_cancel", reasonOr(reason), before,
			map[string]any{"status": "cancelled"})
	})
}

func reasonOr(r string) string {
	if strings.TrimSpace(r) == "" {
		return "No reason given"
	}
	return strings.TrimSpace(r)
}

// ─── Cursor helpers ───────────────────────────────────────────────────────────

func encodeCursor(t time.Time, id uuid.UUID) string {
	raw := fmt.Sprintf("%s|%s", t.UTC().Format(time.RFC3339Nano), id.String())
	return base64.URLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (time.Time, uuid.UUID, error) {
	raw, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, uuid.Nil, errors.New("invalid cursor")
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, uuid.Nil, errors.New("invalid cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, uuid.Nil, errors.New("invalid cursor")
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return time.Time{}, uuid.Nil, errors.New("invalid cursor")
	}
	return t, id, nil
}
