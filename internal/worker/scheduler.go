package worker

import (
	"context"
	"log"
	"ogaos-backend/internal/fees"
	"ogaos-backend/internal/platform"
	"ogaos-backend/internal/reports"
	"os"
	"time"

	"gorm.io/gorm"

	pkgPaystack "ogaos-backend/internal/external/paystack"
)

type Scheduler struct {
	payout       *PayoutWorker
	subscription *SubscriptionWorker
	overdue      *OverdueWorker
	assessment   *AssessmentWorker
}

func NewScheduler(db *gorm.DB, paystackClient *pkgPaystack.Client) *Scheduler {
	return &Scheduler{
		payout:       NewPayoutWorker(db, paystackClient),
		subscription: NewSubscriptionWorker(db),
		overdue:      NewOverdueWorker(db),
		assessment:   NewAssessmentWorker(db),
	}
}

func (s *Scheduler) Start(done <-chan struct{}) {
	if os.Getenv("DISABLE_BACKGROUND_WORKERS") == "true" {
		return
	}
	log.Println("[SCHEDULER] Starting background workers")
	go s.loop("EMAIL", time.Minute, func() { platform.EmailBatch(s.subscription.db) }, done)
	s.subscription.RunExpiry()

	go s.loop("PAYOUT", 10*time.Minute, s.payout.Run, done)
	go s.dailyAtMidnight("SUBSCRIPTION", s.subscription.RunExpiry, done)
	go s.dailyAtMidnight("OVERDUE", s.overdue.Run, done)
	// Monthly customer fees: create the month's bills and send reminders at
	// 00:00 Lagos. Also run once at start-up to catch up after downtime;
	// both steps are idempotent.
	runFees := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		fees.RunDaily(ctx, s.subscription.db, time.Now())
	}
	go runFees()
	go s.dailyAtMidnight("FEES", runFees, done)
	// Weekly summaries publish on Saturdays at 23:55 and monthly ones on the
	// last day of the month at 23:55 (Africa/Lagos). Checking every 5 minutes
	// also catches up after downtime; idle checks are a single small query.
	go s.loop("REPORTS", 5*time.Minute, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		reports.RunDue(ctx, s.subscription.db, time.Now())
	}, done)
	// ASSESSMENT: disabled — feature not implemented yet, don't hit the DB for it.
	// go s.loop("ASSESSMENT", 1*time.Hour, s.assessment.Run, done)
}

func (s *Scheduler) Payout() *PayoutWorker { return s.payout }

// dailyAtMidnight runs fn once every day at 00:00 local time.
// Unlike loop(), it does NOT run immediately on startup — it waits until
// the next midnight, then repeats every 24h from that fixed point.
func (s *Scheduler) dailyAtMidnight(name string, fn func(), done <-chan struct{}) {
	now := time.Now().In(time.FixedZone("Africa/Lagos", 3600))
	nextMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Add(24 * time.Hour)
	wait := time.Until(nextMidnight)

	log.Printf("[SCHEDULER] %s worker started, next run at %s (in %s)", name, nextMidnight.Format(time.RFC3339), wait.Round(time.Second))

	timer := time.NewTimer(wait)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			fn()
			// Re-anchor to the following midnight rather than a plain 24h
			// ticker, so we don't drift if a run takes a while.
			now := time.Now().In(time.FixedZone("Africa/Lagos", 3600))
			next := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Add(24 * time.Hour)
			timer.Reset(time.Until(next))
		case <-done:
			log.Printf("[SCHEDULER] %s worker stopping", name)
			return
		}
	}
}

func (s *Scheduler) loop(name string, interval time.Duration, fn func(), done <-chan struct{}) {
	log.Printf("[SCHEDULER] %s worker started", name)
	fn()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			fn()
		case <-done:
			log.Printf("[SCHEDULER] %s worker stopping", name)
			return
		}
	}
}
