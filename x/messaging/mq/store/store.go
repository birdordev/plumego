package store

import (
	"context"
	"database/sql"
	"time"
)

type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectMySQL    Dialect = "mysql"
)

type SQLConfig struct {
	Dialect          Dialect
	Table            string
	DLQTable         string
	AttemptsTable    string
	EnableAttemptLog bool
	// DeferredExpiration makes PostgreSQL reserve only exclude expired tasks, deferring
	// expiration to the caller's ExpireBatch runs.
	DeferredExpiration bool
	// BlockedClaimsTable is an optional trusted PostgreSQL table or view that excludes
	// tasks with paused claims by task_id.
	BlockedClaimsTable string
	// ReservationScopeTable is an optional trusted PostgreSQL table or view that limits
	// reserve, expiration cleanup and next-availability by task_id. A task's scope
	// membership must stay stable across retries and lease takeovers.
	ReservationScopeTable string
	// TenantRotationTable is an optional trusted PostgreSQL table. The application
	// registers tenant_id upfront and last_turn defaults come from an increasing sequence.
	// Global reserve picks the available tenant with the oldest turn and advances it in
	// the same transaction; tenant-specific reserve keeps the original path.
	TenantRotationTable string
	// PriorityAging promotes PostgreSQL tasks whose wait reached the threshold, reserving
	// by the actual eligibility time first. A zero value keeps strict priority.
	PriorityAging  time.Duration
	AttemptLogHook AttemptLogHook
	Now            func() time.Time
}

// ExpirationOptions specifies the PostgreSQL expiration state partitions, batch limit and time.
type ExpirationOptions struct {
	Leased bool
	Limit  int
	Now    time.Time
}

type AttemptLogError struct {
	Op      string
	TaskID  string
	Attempt int
	Err     error
}

type AttemptLogHook func(ctx context.Context, info AttemptLogError)

func DefaultSQLConfig() SQLConfig {
	return SQLConfig{
		Dialect:          DialectPostgres,
		Table:            "mq_tasks",
		DLQTable:         "mq_task_dlq",
		AttemptsTable:    "mq_task_attempts",
		EnableAttemptLog: false,
		Now:              time.Now,
	}
}

type SQLStore struct {
	db      *sql.DB
	cfg     SQLConfig
	nowFunc func() time.Time
}

// ReplayOptions configures DLQ replay behavior.
type ReplayOptions struct {
	Max           int
	Now           time.Time
	AvailableAt   time.Time
	ResetAttempts bool
}

// ReplayResult reports DLQ replay results.
type ReplayResult struct {
	Replayed  int
	Remaining int
}

// DLQReplayer exposes DLQ replay operations when supported.
type DLQReplayer interface {
	ReplayDLQ(ctx context.Context, opts ReplayOptions) (ReplayResult, error)
}

type MemConfig struct {
	Now func() time.Time
}

func DefaultMemConfig() MemConfig {
	return MemConfig{Now: time.Now}
}
