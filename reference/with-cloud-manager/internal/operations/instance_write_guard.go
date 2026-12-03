package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/provider"
)

func priorityCloudInstanceDispatch(w work) bool {
	return w.ResourceKind == provider.Instance && publicCloudProvider(w.binding.Provider)
}

func matchesPreparedInstanceWrite(intent, current work) bool {
	if intent.instanceResize != current.instanceResize || intent.retirement != current.retirement ||
		intent.retirementScope != current.retirementScope || intent.retirementDiskScope != current.retirementDiskScope {
		return false
	}
	if intent.Action == "create" && (intent.launch.InstanceSpec != current.launch.InstanceSpec ||
		intent.launch.token != current.launch.token || intent.launch.revisions != current.launch.revisions) {
		return false
	}
	if intent.PowerCorrectionIntent == nil || current.PowerCorrectionIntent == nil {
		return intent.PowerCorrectionIntent == current.PowerCorrectionIntent
	}
	return *intent.PowerCorrectionIntent == *current.PowerCorrectionIntent
}

// rejectStaleInstanceDispatch runs after the dispatch record commits, before the provider can receive a mutation.
func (s Store) rejectStaleInstanceDispatch(ctx context.Context, task mq.Task, intent work) (bool, error) {
	if !priorityCloudInstanceDispatch(intent) {
		return false, nil
	}
	err := s.authorizeOperationWrite(ctx, task, intent)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, mq.ErrLeaseLost) {
		return true, err
	}
	const reason = "dispatch_unavailable"
	return true, s.recordWorkerResult(context.WithoutCancel(ctx), task, workerResult{status: "failed", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		return writeTransition(ctx, tx, intent.ID, "applying", "failed", reason, "")
	})
}
