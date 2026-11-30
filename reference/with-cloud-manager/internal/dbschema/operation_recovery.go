package dbschema

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type OperationRecoveryState struct {
	Generation int64     `json:"generation,string"`
	Frozen     bool      `json:"frozen"`
	ThawedAt   time.Time `json:"thawed_at,omitzero"`
}

func (s OperationRecoveryState) Equal(other OperationRecoveryState) bool {
	return s.Generation == other.Generation && s.Frozen == other.Frozen && s.ThawedAt.Equal(other.ThawedAt)
}

func (s OperationRecoveryState) ValidAt(at time.Time) bool {
	switch {
	case at.IsZero() || s.Generation < 0:
		return false
	case s.Generation == 0:
		return !s.Frozen && s.ThawedAt.IsZero()
	case s.Frozen:
		return s.ThawedAt.IsZero()
	default:
		return !s.ThawedAt.IsZero() && !s.ThawedAt.After(at)
	}
}

// ReadOperationRecovery 从调用方事务读取已提交的恢复状态与数据库快照时间。
func ReadOperationRecovery(ctx context.Context, tx *sql.Tx) (OperationRecoveryState, time.Time, error) {
	var state OperationRecoveryState
	var at time.Time
	var thawedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp(),f.generation,f.frozen,thaw.recorded_at
		FROM cmp_operation_recovery_fence AS f
		LEFT JOIN cmp_operation_recovery_fence_events AS thaw ON thaw.generation=f.generation AND thaw.action='thaw'
		WHERE f.singleton`).Scan(&at, &state.Generation, &state.Frozen, &thawedAt); err != nil {
		return OperationRecoveryState{}, time.Time{}, err
	}
	state.ThawedAt = thawedAt.Time.UTC()
	if !state.ValidAt(at) {
		return OperationRecoveryState{}, time.Time{}, errors.New("operation recovery snapshot is invalid")
	}
	return state, at.UTC(), nil
}
