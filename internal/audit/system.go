package audit

import "context"

// Severity of a system event.
type Severity string

// Severities and the event types used so far (LLD 08 section 7).
const (
	Info  Severity = "INFO"
	Warn  Severity = "WARN"
	Error Severity = "ERROR"

	JobDeadLetter       = "JOB_DEAD_LETTER"
	OutboxStuck         = "OUTBOX_STUCK"
	EmailFailed         = "EMAIL_FAILED"
	EmailQuotaHigh      = "EMAIL_QUOTA_HIGH"
	SchedulerLoopFailed = "SCHEDULER_LOOP_FAILED"
	SystemEventsPurged  = "SYSTEM_EVENTS_PURGED"
)

// DeadLetter records a task that ran out of retries.
func (s *SystemEvents) DeadLetter(ctx context.Context, taskType string) error {
	return s.Record(ctx, Error, JobDeadLetter, map[string]any{"task": taskType})
}

// StuckOutbox records events that have waited too long for the queue.
func (s *SystemEvents) StuckOutbox(ctx context.Context, count int) error {
	return s.Record(ctx, Error, OutboxStuck, map[string]any{"count": count})
}
