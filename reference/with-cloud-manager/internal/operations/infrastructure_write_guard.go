package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/provider"
)

func priorityCloudInfrastructureDispatch(w work) bool {
	if !publicCloudProvider(w.binding.Provider) {
		return false
	}
	switch w.ResourceKind {
	case provider.Instance, provider.Network, provider.Subnet, provider.SecurityGroup, provider.SecurityGroupRule,
		provider.ElasticIP, provider.Volume, provider.Snapshot, provider.Image:
		return true
	default:
		return false
	}
}

func matchesPreparedInfrastructureWrite(intent, current work) bool {
	if intent.ResourceKind == provider.Instance {
		return matchesPreparedInstanceWrite(intent, current)
	}
	if !matchesPreparedNetworkIntent(intent.network, current.network) {
		return false
	}
	switch intent.ResourceKind {
	case provider.Network, provider.Subnet, provider.SecurityGroup, provider.SecurityGroupRule, provider.ElasticIP:
		return intent.networkDeletion == current.networkDeletion && intent.networkDeletionScope == current.networkDeletionScope &&
			intent.elasticIP == current.elasticIP && intent.elasticIPScope == current.elasticIPScope && intent.ruleScope == current.ruleScope
	case provider.Volume, provider.Snapshot:
		return intent.volumeSpec == current.volumeSpec && intent.volumeResize == current.volumeResize && intent.volumeRelease == current.volumeRelease &&
			intent.restore == current.restore && intent.snapshot == current.snapshot && intent.snapshotScope == current.snapshotScope
	case provider.Image:
		return intent.imageCopy == current.imageCopy
	default:
		return false
	}
}

func matchesPreparedNetworkIntent(intent, current networkIntent) bool {
	if intent.Rule == nil || current.Rule == nil {
		return intent == current
	}
	if *intent.Rule != *current.Rule {
		return false
	}
	intent.Rule, current.Rule = nil, nil
	return intent == current
}

// rejectStaleInfrastructureDispatch runs after the dispatch record commits and before the provider mutation.
func (s Store) rejectStaleInfrastructureDispatch(ctx context.Context, task mq.Task, intent work) (bool, error) {
	if !priorityCloudInfrastructureDispatch(intent) {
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
