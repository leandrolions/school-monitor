package application

import (
	"context"
	"time"

	"school-monitor/internal/domain"
)

// Repository keeps analysis results and their notifications atomic.
type Repository interface {
	GroupLabel(context.Context, string) (string, error)
	Pending(context.Context) ([]domain.Message, error)
	PreviousForGroup(context.Context, string) ([]domain.Message, error)
	Known(context.Context) ([]domain.Event, error)
	CommitAnalysis(context.Context, []domain.Message, []domain.Event, []domain.Notification) error
	Enqueue(context.Context, domain.Notification) error
	NextNotification(context.Context) (*domain.Notification, error)
	MarkSent(context.Context, string) error
	SummaryDay(context.Context) (string, error)
	MessageCount(context.Context, string) (int, error)
	CommitSummary(context.Context, string, domain.Notification) error
	PruneExpiredEvents(context.Context, time.Time) error
}
type Analyzer interface {
	Extract(context.Context, domain.AnalysisInput) (domain.Analysis, error)
}
type Notifier interface {
	Send(context.Context, string) error
}

type AnalysisTracker interface {
	BeginAnalysis(context.Context, domain.AnalysisRecord) (int64, error)
	FailAnalysis(context.Context, int64, string, string, []domain.AnalysisDecision) error
	CommitTrackedAnalysis(context.Context, int64, []domain.Message, []domain.Event, []domain.Notification, []domain.AnalysisDecision) error
}
type DeliveryTracker interface {
	BeginDelivery(context.Context, string) (int64, error)
	FinishDelivery(context.Context, int64, string, string, string) error
}
