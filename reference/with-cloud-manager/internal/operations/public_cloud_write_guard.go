package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/provider"
)

func requiresAdapterWriteGuard(w work) bool {
	return w.ResourceKind == provider.BareMetal || isBucketSettingMutation(w.Action) || w.Action == createDatabaseBackup || w.Action == setLoadBalancerTLSPolicy ||
		w.Action == createCacheBackup || w.Action == recoverCacheInstance || w.databaseRecovery.DestinationID != ""
}

func checksPublicCloudWriteAtSend(kind provider.Kind, action string) bool {
	switch kind {
	case provider.Instance:
		return action == "create" || action == "delete" || action == retireInstance || instancePowerAction(action) || volumeAction(action)
	case provider.Volume:
		return action == createVolume || action == resizeVolume || action == releaseVolume || action == restoreSnapshot
	case provider.Snapshot:
		return action == createSnapshot || action == deleteSnapshot || action == rollbackSnapshot
	case provider.Image:
		return action == createImage || action == deleteImage
	case provider.Network:
		return action == "create-network" || action == deleteNetwork
	case provider.Subnet:
		return action == "create-subnet" || action == deleteSubnet
	case provider.SecurityGroup:
		return action == "create-security-group" || action == deleteSecurityGroup
	case provider.SecurityGroupRule:
		return action == "create-security-group-rule" || action == revokeSecurityRule
	case provider.ElasticIP:
		return action == createElasticIP || action == releaseElasticIP || isElasticIPBinding(action)
	case provider.DNSZone:
		return isDNSRecordMutation(action)
	case provider.LoadBalancer:
		return isLoadBalancerRename(action) || action == setLoadBalancerBackendWeight || action == setLoadBalancerTLSPolicy
	case provider.DatabaseInstance:
		return action == renameDatabaseInstance || action == recoverDatabaseInstance
	case provider.CacheInstance:
		return action == renameCacheInstance
	default:
		return false
	}
}

func (s Store) guardPublicCloudWrite(task mq.Task, intent *work, client provider.InstanceOperator) provider.InstanceOperator {
	if guard, ok := client.(provider.OperationWriteGuard); ok && publicCloudProvider(intent.binding.Provider) {
		intent.guardWriteAtSend = true
		return guard.WithOperationWriteGuard(func(ctx context.Context) error {
			return s.authorizeOperationWrite(ctx, task, *intent)
		})
	}
	return client
}

func matchesPreparedPublicCloudWrite(intent, current work) bool {
	switch intent.ResourceKind {
	case provider.Instance:
		return matchesPreparedInstanceWrite(intent, current)
	case provider.Network, provider.Subnet, provider.SecurityGroup, provider.SecurityGroupRule, provider.ElasticIP:
		return matchesPreparedNetworkIntent(intent.network, current.network) &&
			intent.networkDeletion == current.networkDeletion && intent.networkDeletionScope == current.networkDeletionScope &&
			intent.elasticIP == current.elasticIP && intent.elasticIPScope == current.elasticIPScope && intent.ruleScope == current.ruleScope
	case provider.Volume, provider.Snapshot:
		return matchesPreparedNetworkIntent(intent.network, current.network) &&
			intent.volumeSpec == current.volumeSpec && intent.volumeResize == current.volumeResize && intent.volumeRelease == current.volumeRelease &&
			intent.restore == current.restore && intent.snapshot == current.snapshot && intent.snapshotScope == current.snapshotScope
	case provider.Image:
		return matchesPreparedNetworkIntent(intent.network, current.network) && intent.imageCopy == current.imageCopy
	case provider.DNSZone:
		return matchesPreparedDNSWrite(intent, current)
	case provider.LoadBalancer:
		return matchesPreparedLoadBalancerWrite(intent, current)
	case provider.DatabaseInstance:
		return intent.databaseRename == current.databaseRename
	case provider.CacheInstance:
		return intent.cacheRename == current.cacheRename
	case provider.ObjectBucket, provider.KubernetesCluster:
		// 存储桶设置和工作负载意图由 authorizeOperationWrite 校验。
		return true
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

// rejectStalePublicCloudDispatch 在派发账本提交后复核直接发送的写操作。
func (s Store) rejectStalePublicCloudDispatch(ctx context.Context, task mq.Task, intent work) (bool, error) {
	if !publicCloudProvider(intent.binding.Provider) || requiresAdapterWriteGuard(intent) || intent.guardWriteAtSend ||
		intent.Action == scaleWorkload || intent.Action == restartWorkload {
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
