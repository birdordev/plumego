package scheduler

import "time"

// Store persists named delay jobs. WithStore keeps new jobs in memory on
// save failure. WithRequiredStore rejects them. Both reject failed replacements.
type Store interface {
	// Save upserts by ID. Implementations should preserve the prior record on error.
	Save(job StoredJob) error
	// Delete removes a persisted job. Cancel may retry deletion after an error.
	// Terminal execution cleanup retries once immediately. If both attempts
	// fail, the configured logger reports the failure and a remaining record
	// may be restored and executed again after restart.
	Delete(id JobID) error
	// List may return readable jobs together with an error for other records.
	List() ([]StoredJob, error)
}

// StoredJob captures the serialized form of a scheduled job.
type StoredJob struct {
	ID               JobID
	Kind             string
	RunAt            time.Time
	TaskName         string
	Group            string
	Tags             []string
	Timeout          time.Duration
	Overlap          OverlapPolicy
	Retry            RetrySpec
	CreatedAt        time.Time
	Dependencies     []JobID
	DependencyPolicy DependencyFailurePolicy
}

// RetrySpec is a serializable retry policy.
type RetrySpec struct {
	MaxAttempts int
	MaxBackoff  time.Duration
	Kind        string
	BaseDelay   time.Duration
}
