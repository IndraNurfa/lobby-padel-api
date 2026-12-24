package audit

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
