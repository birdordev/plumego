package operations

import (
	"context"
	"database/sql"
	"errors"
)

func readOperationEvidenceLifecycle(ctx context.Context, tx *sql.Tx, id string) (_ OperationEvidenceLifecycle, retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+operationEventFields+` FROM cmp_instance_operation_events
		WHERE operation_id=$1 AND status IN ('queued','applying','succeeded') ORDER BY event_id LIMIT 4`, id)
	if err != nil {
		return OperationEvidenceLifecycle{}, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	var events []OperationEvent
	for rows.Next() {
		event, err := scanOperationEvent(rows)
		if err != nil {
			return OperationEvidenceLifecycle{}, err
		}
		event.CursorFingerprint = event.CursorFingerprintFor(id)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return OperationEvidenceLifecycle{}, err
	}
	if len(events) != 3 {
		return OperationEvidenceLifecycle{}, ErrConflict
	}
	result := OperationEvidenceLifecycle{Approval: events[0], Dispatch: events[1], Complete: events[2]}
	if !result.Valid(id) {
		return OperationEvidenceLifecycle{}, ErrConflict
	}
	return result, nil
}

type OperationEvidenceLifecycle struct {
	Approval OperationEvent `json:"approval"`
	Dispatch OperationEvent `json:"dispatch"`
	Complete OperationEvent `json:"complete"`
}

func (l OperationEvidenceLifecycle) Valid(id string) bool {
	approval, dispatch, complete := l.Approval, l.Dispatch, l.Complete
	return approval.Status == "queued" && dispatch.Status == "applying" && complete.Status == "succeeded" &&
		approval.Sequence > 0 && approval.Sequence < dispatch.Sequence && dispatch.Sequence < complete.Sequence &&
		!approval.RecordedAt.IsZero() && !dispatch.RecordedAt.Before(approval.RecordedAt) && !complete.RecordedAt.Before(dispatch.RecordedAt) &&
		approval.CursorFingerprint == approval.CursorFingerprintFor(id) && dispatch.CursorFingerprint == dispatch.CursorFingerprintFor(id) &&
		complete.CursorFingerprint == complete.CursorFingerprintFor(id)
}

func (l OperationEvidenceLifecycle) SameEvents(other OperationEvidenceLifecycle) bool {
	return l.Approval.CursorFingerprint == other.Approval.CursorFingerprint &&
		l.Dispatch.CursorFingerprint == other.Dispatch.CursorFingerprint && l.Complete.CursorFingerprint == other.Complete.CursorFingerprint
}
