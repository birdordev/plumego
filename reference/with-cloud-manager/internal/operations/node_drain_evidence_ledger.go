package operations

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

func readNodeDrainEvidenceLifecycle(ctx context.Context, tx *sql.Tx, id string) (_ NodeDrainEvidenceLifecycle, retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+operationEventFields+` FROM cmp_instance_operation_events
		WHERE operation_id=$1 AND status IN ('queued','applying','succeeded') ORDER BY event_id LIMIT 4`, id)
	if err != nil {
		return NodeDrainEvidenceLifecycle{}, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	var events []OperationEvent
	for rows.Next() {
		event, err := scanOperationEvent(rows)
		if err != nil {
			return NodeDrainEvidenceLifecycle{}, err
		}
		event.CursorFingerprint = event.CursorFingerprintFor(id)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return NodeDrainEvidenceLifecycle{}, err
	}
	if len(events) != 3 {
		return NodeDrainEvidenceLifecycle{}, ErrConflict
	}
	result := NodeDrainEvidenceLifecycle{Approval: events[0], Dispatch: events[1], Complete: events[2]}
	if !result.Valid(id) {
		return NodeDrainEvidenceLifecycle{}, ErrConflict
	}
	return result, nil
}

func ValidNodeDrainEvidenceSteps(node provider.NodeDrainTarget, lifecycle NodeDrainEvidenceLifecycle, steps []NodeDrainStep) bool {
	if len(steps) == 0 || len(steps) > maxNodeDrainSteps {
		return false
	}
	seen := make(map[string]struct{}, len(steps))
	for i, step := range steps {
		_, duplicate := seen[step.UID]
		if step.Ordinal != i+1 || !step.target(node).Valid() || duplicate || step.Phase != "absent" ||
			step.Sends < 1 || step.Sends > maxNodeDrainSends || step.ArmedAt.IsZero() || step.AbsentAt.IsZero() ||
			step.ArmedAt.Before(lifecycle.Approval.RecordedAt) || step.AbsentAt.Before(step.ArmedAt) ||
			step.AbsentAt.After(lifecycle.Complete.RecordedAt) || (i > 0 && step.ArmedAt.Before(steps[i-1].AbsentAt)) {
			return false
		}
		seen[step.UID] = struct{}{}
	}
	return true
}
