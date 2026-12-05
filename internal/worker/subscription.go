package worker

import (
	"gorm.io/gorm"
	"log"
	"ogaos-backend/internal/platform"
)

type SubscriptionWorker struct{ db *gorm.DB }

func NewSubscriptionWorker(db *gorm.DB) *SubscriptionWorker { return &SubscriptionWorker{db} }
func (w *SubscriptionWorker) RunExpiry() {
	if err := platform.Daily(w.db); err != nil {
		log.Printf("Daily subscription job failed: %v", err)
	}
}
