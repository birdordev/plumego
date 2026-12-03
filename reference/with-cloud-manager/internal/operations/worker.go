package operations

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

type ConnectOperator func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error)

type work struct {
	queueTopic               string
	bareMetalDeployment      bool
	retirement               provider.InstanceRetirement
	cacheRename              provider.CacheRename
	databaseBackup           provider.DatabaseBackupCreate
	databaseBackupReceipt    provider.DatabaseBackupReceipt
	databaseBackupDispatchAt time.Time
	cacheBackup              provider.CacheBackupCreate
	cacheBackupProvider      string
	cacheBackupReceipt       provider.CacheBackupReceipt
	cacheBackupCredential    int64
	cacheBackupDispatchedAt  time.Time
	databaseRename           provider.DatabaseRename
	databaseRecovery         provider.DatabaseRecovery
	cacheRecovery            provider.CacheRecovery
	cacheRecoveryToken       string
	cacheRecoveryBatch       provider.ClassicCacheRecoveryBatch
	cacheRecoveryBatchDigest [32]byte
	volumeRelease            provider.VolumeRelease
	volumeSpec               provider.VolumeSpec
	bucketVersioning         provider.BucketVersioningChange
	bucketEncryptionLocation string
	bucketPublicAccessBlock  BucketPublicAccessBlockView
	instanceResize           provider.InstanceResize
	volumeResize             provider.VolumeResize
	workloadScale            provider.WorkloadScaleChange
	workloadScaleVersion     string
	Operation
	actor                                identity.Scope
	binding                              identity.CloudAccountBinding
	ownership, credential, membership    int64
	volumeRevision                       int64
	retirementScope, retirementDiskScope int64
	ruleScope                            int64
	elasticIPScope                       int64
	snapshotScope                        int64
	restore                              provider.SnapshotRestoreSpec
	snapshot                             provider.SnapshotTarget
	elasticIP                            provider.ElasticIPBinding
	launch                               launch
	network                              networkIntent
	networkDeletion                      provider.NetworkDeletionTarget
	networkDeletionScope                 int64
	imageCopy                            imageCopyIntent
	rename                               provider.LoadBalancerRename
	backendWeight                        provider.LoadBalancerBackendWeight
	backendDetach                        provider.LoadBalancerBackendTarget
	backendDetachBinding                 string
	backendAttach                        provider.LoadBalancerBackendAttach
	dnsDeletion                          provider.DNSRecordDeletion
	dnsUpdate                            provider.DNSRecordUpdate
	dnsStatus                            provider.DNSRecordStatusChange
	dnsCreation                          dnsRecordCreation
	backendAttachBinding                 string
}

const accountingTimeout = pgretry.QueryTimeout
const workerRetryDelay = 15 * time.Second

func (s Store) RunWorker(ctx context.Context, connect ConnectOperator) error {
	return pgretry.Run(ctx, "operation worker", func(ctx context.Context) (bool, error) {
		return s.step(ctx, connect)
	})
}

func (s Store) dbTime(ctx context.Context) (time.Time, error) {
	var stamp time.Time
	err := s.db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&stamp)
	return stamp, err
}

func (s Store) step(ctx context.Context, connect ConnectOperator) (bool, error) {
	claim, cancelClaim := context.WithTimeout(ctx, pgretry.QueryTimeout)
	now, err := s.dbTime(claim)
	if err != nil {
		cancelClaim()
		return false, err
	}
	topics := []string{topic, powerCorrectionTopic, deletionObservationTopic, volumeObservationTopic,
		alibabaDeletionObservationTopic, tencentRetirementObservationTopic, huaweiDeletionObservationTopic, alibabaClassicListenerRenameTopic,
		alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic, dnsCNAMETopic, dnsMXTopic, dnsTXTTopic, cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic, cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic, bucketPublicAccessBlockTopic, databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic, databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic, workloadRestartTopic, nodeSchedulingTopic, nodeDrainTopic}
	tasks, err := s.reserveWorkerTask(claim, mq.ReserveOptions{Topics: topics, Limit: 1, Lease: 90 * time.Second, ConsumerID: rand.Text(), Now: now})
	if claimErr := claim.Err(); claimErr != nil && errors.Is(err, sql.ErrTxDone) {
		// 取消可能先触发 database/sql 自动回滚，再由提交返回已结束事务。
		err = claimErr
	}
	cancelClaim()
	if err != nil || len(tasks) == 0 {
		return false, err
	}
	task := tasks[0]
	attempt, cancel := context.WithTimeout(ctx, 45*time.Second)
	worker := s
	if s.connectBudgeted != nil || s.meterSiteReads {
		worker.readBudget = &operationReadBudget{}
	}
	var throttles operationThrottles
	retry, err := worker.process(attempt, task, throttles.connector(worker.workerConnector(task, connect)))
	cancel()
	if worker.readBudget != nil && worker.readBudget.blocked != nil {
		err = worker.readBudget.blocked
	}
	if errors.Is(err, mq.ErrLeaseLost) || errors.Is(err, errDispatchDeferred) || errors.Is(err, errWorkloadDeferred) || errors.Is(err, errObservationDeferred) {
		return true, nil
	}
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer stop()
	if len(throttles) != 0 {
		cooldownErr := pgretry.Retry(cleanup, func(ctx context.Context) error {
			return s.recordAccountCooldowns(ctx, task, throttles)
		})
		if cooldownErr != nil {
			if errors.Is(cooldownErr, mq.ErrLeaseLost) {
				return true, nil
			}
			return true, errors.Join(err, cooldownErr)
		}
	}
	var deferred *operationReadDeferred
	if errors.As(err, &deferred) {
		err := pgretry.Retry(cleanup, func(ctx context.Context) error {
			return s.withLease(ctx, task, func(tx *sql.Tx) error {
				return deferOperation(ctx, tx, task, deferred.retryAt)
			})
		})
		if errors.Is(err, mq.ErrLeaseLost) {
			err = nil
		}
		return true, err
	}
	if err != nil {
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			return true, err
		}
		retry = true
	}
	err = pgretry.Retry(cleanup, func(ctx context.Context) error {
		return s.finishWorkerTask(ctx, task, retry)
	})
	if errors.Is(err, mq.ErrLeaseLost) {
		return true, nil
	}
	return true, err
}

func (s Store) finishWorkerTask(ctx context.Context, task mq.Task, retry bool) error {
	now, err := s.dbTime(ctx)
	if err != nil {
		return err
	}
	if retry {
		return s.queue.Release(ctx, task.ID, task.LeaseOwner, mq.ReleaseOptions{Now: now, RetryAt: now.Add(workerRetryDelay)})
	}
	return s.queue.Ack(ctx, task.ID, task.LeaseOwner, now)
}

func (s Store) reserveWorkerTask(ctx context.Context, opts mq.ReserveOptions) ([]mq.Task, error) {
	if s.powerObservation != nil {
		return s.queue.ReserveTenantTask(ctx, opts, s.workerTenant, s.powerObservation.operation)
	}
	if s.workerTenant != "" {
		return s.queue.ReserveTenant(ctx, opts, s.workerTenant)
	}
	return s.queue.Reserve(ctx, opts)
}

func terminal(status string) bool {
	return status == "succeeded" || status == "failed" || status == "needs_review"
}

func (s Store) process(ctx context.Context, task mq.Task, connect operationConnector) (bool, error) {
	w, err := s.prepare(ctx, task, false)
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, w)
	}
	if err != nil || terminal(w.Status) || w.Status == "awaiting_approval" {
		return false, err
	}

	if w.Action == scaleWorkload {
		return s.processWorkloadScale(ctx, task, w)
	}
	if w.Action == restartWorkload {
		return s.processWorkloadRestart(ctx, task, w)
	}
	if w.Action == setNodeScheduling {
		return s.processNodeScheduling(ctx, task, w)
	}
	if w.Action == drainNode {
		return s.processNodeDrain(ctx, task, w)
	}
	client, err := connect(ctx, operationTarget{account: w.Account, region: w.Region, action: w.Action, binding: w.binding, preflight: w.Status == "queued"})
	if err != nil {
		if errors.Is(err, identity.ErrForbidden) || task.Attempts >= task.MaxAttempts {
			return false, s.endUnavailable(ctx, task, w)
		}
		return true, nil
	}
	scope := provider.Scope{Provider: w.binding.Provider, RemoteIdentity: w.binding.RemoteIdentity, Region: w.Region, Kind: provider.Instance}
	if observation := s.powerObservation; observation != nil && w.ID == observation.operation &&
		w.ResourceKind == provider.Instance && (w.Action == "start" || w.Action == "stop") {
		client = observation.observe(w.actor, w.Operation, scope.Provider, client)
	}
	if w.ResourceKind == provider.BareMetal {
		if closer, ok := client.(interface{ Close() }); ok {
			defer closer.Close()
		}
		scope.Kind = provider.BareMetal
	}
	if w.Status == "queued" && requiresAdapterWriteGuard(w) {
		guard, ok := client.(provider.OperationWriteGuard)
		if !ok {
			return false, s.endUnavailable(ctx, task, w)
		}
		client = guard.WithOperationWriteGuard(func(ctx context.Context) error {
			return s.authorizeOperationWrite(ctx, task, w)
		})
	}
	if scope.Kind == provider.BareMetal {
		return s.processBareMetalPower(ctx, task, w, client, scope)
	}
	if w.Action == retireInstance {
		return s.processInstanceRetirement(ctx, task, w, client, scope)
	}
	if w.Action == "create" {
		return s.processCreation(ctx, task, w, client, scope)
	}
	if w.Action == copyImage {
		return s.processImageCopy(ctx, task, w, client, connect)
	}
	if w.Action == createImage {
		return s.processImageCreation(ctx, task, w, client, scope)
	}
	if isNetworkDeletion(w.Action) {
		return s.processNetworkDeletion(ctx, task, w, client, scope)
	}
	if w.Action == deleteImage {
		return s.processImageDeletion(ctx, task, w, client, scope)
	}
	if w.Action == deleteSnapshot {
		return s.processSnapshotDeletion(ctx, task, w, client, scope)
	}
	if w.Action == rollbackSnapshot {
		return s.processSnapshotRollback(ctx, task, w, client, scope)
	}
	if w.Action == createVolume {
		return s.processVolumeCreation(ctx, task, w, client, scope)
	}
	if w.Action == restoreSnapshot {
		return s.processSnapshotRestore(ctx, task, w, client, scope)
	}
	if w.Action == createSnapshot {
		return s.processSnapshot(ctx, task, w, client, scope)
	}
	if isNetworkCreation(w.Action) {
		return s.processNetwork(ctx, task, w, client, scope)
	}
	if w.Action == revokeSecurityRule {
		return s.processSecurityRuleRevocation(ctx, task, w, client, scope)
	}
	if w.Action == releaseElasticIP || isElasticIPBinding(w.Action) {
		return s.processElasticIPChange(ctx, task, w, client, scope)
	}
	if w.Action == setLoadBalancerBackendWeight {
		return s.processLoadBalancerBackendWeight(ctx, task, w, client, scope)
	}
	if w.Action == detachLoadBalancerBackend {
		return s.processLoadBalancerBackendDetach(ctx, task, w, client, scope)
	}
	if w.Action == attachLoadBalancerBackend {
		return s.processLoadBalancerBackendAttach(ctx, task, w, client, scope)
	}
	if w.Action == createDNSRecord {
		return s.processDNSRecordCreation(ctx, task, w, client, scope)
	}
	if w.Action == deleteDNSRecord {
		return s.processDNSRecordDeletion(ctx, task, w, client, scope)
	}
	if w.Action == updateDNSRecord {
		return s.processDNSRecordUpdate(ctx, task, w, client, scope)
	}
	if w.Action == setDNSRecordStatus {
		return s.processDNSRecordStatus(ctx, task, w, client, scope)
	}
	if isLoadBalancerRename(w.Action) {
		return s.processLoadBalancerRename(ctx, task, w, client, scope)
	}
	if w.Action == renameCacheInstance {
		return s.processCacheRename(ctx, task, w, client, scope)
	}
	if w.Action == createDatabaseBackup {
		return s.processDatabaseBackup(ctx, task, w, client, scope)
	}
	if w.Action == createCacheBackup {
		return s.processCacheBackup(ctx, task, w, client, scope)
	}
	if w.Action == releaseVolume {
		return s.processVolumeRelease(ctx, task, w, client, scope)
	}
	if w.Action == enableBucketEncryption {
		return s.processBucketEncryption(ctx, task, w, client, scope)
	}
	if w.Action == enableBucketPublicAccessBlock {
		return s.processBucketPublicAccessBlock(ctx, task, w, client, scope)
	}
	if w.Action == setBucketVersioning {
		return s.processBucketVersioning(ctx, task, w, client, scope)
	}
	if w.Action == resizeInstance {
		return s.processInstanceResize(ctx, task, w, client, scope)
	}
	if w.Action == resizeVolume {
		return s.processVolumeResize(ctx, task, w, client, scope)
	}
	if w.Action == renameDatabaseInstance {
		return s.processDatabaseRename(ctx, task, w, client, scope)
	}
	if w.Action == recoverCacheInstance {
		return s.processCacheRecovery(ctx, task, w, client, scope)
	}
	if w.Action == recoverDatabaseInstance {
		return s.processDatabaseRecovery(ctx, task, w, client, scope)
	}
	if volumeAction(w.Action) {
		return s.processVolume(ctx, task, w, client, scope)
	}
	if w.Status == "queued" {
		return s.dispatchInstance(ctx, task, w, client, scope)
	}

	if w.Action == "reboot" {
		return s.observeReboot(ctx, task, w, client, scope)
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	if w.Action == "delete" && preservesDeletionDisks(scope.Provider) {
		return s.observePreservingDeletion(ctx, task, w, scope, client)
	}
	if w.Action == "delete" && w.ProviderRequestID != "" {
		if observer, ok := client.(provider.DeletionObserver); ok {
			return s.observeDeletion(ctx, task, w, scope, observer)
		}
	}
	if w.Action == "delete" && (publicCloudProvider(scope.Provider) ||
		(reviewedInstanceObservation(w.Operation) && scope.Provider != "aws-ec2")) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "deletion_completion_requires_evidence", "")
	}
	object, err := client.Observe(ctx, scope, w.AssetID)
	if err == nil && object.ID == w.AssetID && reached(w.Action, object.Status) {
		if w.Action == "delete" {
			return false, s.settleInstanceDeletion(ctx, task, w, "succeeded", "desired_state_observed")
		}
		return false, s.confirmInstancePower(ctx, task, w, object.Status)
	}
	if task.Attempts >= task.MaxAttempts {
		return false, s.transition(ctx, task, w.Status, "needs_review", "observation_budget_exhausted", "")
	}
	return true, nil
}

func (s Store) dispatchInstance(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	send := func(ctx context.Context) (string, error) {
		return client.ApplyInstance(ctx, scope, w.AssetID, w.Action)
	}
	var prepareSend func() (func(context.Context) (string, error), error)
	var remote provider.Object
	var preservedDisks *provider.PreservedDeletionDisks
	var observeNotBefore time.Time
	if preparer, ok := client.(provider.BareMetalPowerPreparer); ok && w.ResourceKind == provider.BareMetal {
		prepareSend = func() (func(context.Context) (string, error), error) {
			dispatch, err := preparer.PrepareBareMetalPower(ctx, scope, w.AssetID, w.Action)
			if err != nil || dispatch == nil {
				return nil, err
			}
			return func(ctx context.Context) (string, error) {
				var err error
				observeNotBefore, err = dispatch(ctx)
				return "", err
			}, nil
		}
	} else if w.Action == "delete" && preservesDeletionDisks(scope.Provider) {
		prepareSend = func() (func(context.Context) (string, error), error) {
			preserver, ok := client.(provider.InstanceDeletionPreserver)
			if !ok {
				return nil, &provider.Failure{Kind: provider.Unsupported}
			}
			plan, send, err := preserver.PreparePreservingDeletion(ctx, scope, w.AssetID)
			if err == nil {
				preservedDisks = &plan
			}
			return send, err
		}
	} else if w.PowerCorrectionIntent != nil {
		prepareSend = func() (func(context.Context) (string, error), error) {
			preparer, ok := client.(provider.InstancePowerObservationPreparer)
			if !ok {
				return nil, &provider.Failure{Kind: provider.Unsupported}
			}
			var prepared func(context.Context) (string, error)
			var err error
			remote, prepared, err = preparer.PrepareObservedInstancePower(ctx, scope, w.AssetID, w.Action)
			if err == nil && (remote.ID != w.AssetID || inventory.InstancePowerState(scope.Provider, remote.Status) == "") {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			return prepared, err
		}
	} else if preparer, ok := client.(provider.InstanceDeletionPreparer); ok && w.Action == "delete" {
		prepareSend = func() (func(context.Context) (string, error), error) {
			return preparer.PrepareInstanceDeletion(ctx, scope, w.AssetID)
		}
	} else if preparer, ok := client.(provider.InstancePowerPreparer); ok && instancePowerAction(w.Action) {
		prepareSend = func() (func(context.Context) (string, error), error) {
			return preparer.PrepareInstancePower(ctx, scope, w.AssetID, w.Action)
		}
	}
	if prepareSend != nil {
		prepared, err := prepareSend()
		if err != nil || prepared == nil || ctx.Err() != nil {
			if task.Attempts < task.MaxAttempts && (ctx.Err() != nil || remotePreflightRetryable(err)) {
				return true, nil
			}
			reason := "power_target_unconfirmed"
			switch {
			case provider.IsFailure(err, provider.DeletionDisabled):
				reason = "provider_deletion_disabled"
			case w.Action == "delete":
				reason = "deletion_preconditions_unconfirmed"
			case provider.IsFailure(err, provider.PowerDisabled):
				reason = "provider_power_disabled"
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
			defer cancel()
			return false, s.transition(cleanup, task, w.Status, "failed", reason, "")
		}
		if w.PowerCorrectionIntent != nil &&
			inventory.InstancePowerState(scope.Provider, remote.Status) == w.PowerCorrectionIntent.DesiredState {
			return false, s.confirmInstancePower(ctx, task, w, remote.Status)
		}
		send = prepared
	}

	armed, err := s.prepareMutation(ctx, task, true, preservedDisks)
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return false, s.endUnavailable(ctx, task, armed)
	}
	if err != nil {
		return false, err
	}
	if armed.Status != "applying" {
		return false, mq.ErrLeaseLost
	}
	if armed.bareMetalDeployment {
		return false, s.transition(ctx, task, "applying", "failed", "deployment_binding_changed", "")
	}
	if blocked, err := s.rejectStalePublicCloudDispatch(ctx, task, w); blocked {
		return false, err
	}
	requestID, callErr := send(ctx)
	if handled, err := s.finishRedfishFinalReadDeferral(ctx, task, armed, callErr); handled {
		return false, err
	}
	state, reason := "observing", "provider_accepted"
	switch {
	case errors.Is(callErr, errOperationWriteDenied):
		state, reason = "failed", "dispatch_unavailable"
	case provider.IsFailure(callErr, provider.PowerAlreadyInState):
		reason = "power_already_in_state"
	case provider.IsFailure(callErr, provider.DeletionBlocked):
		state, reason = "failed", "deletion_preconditions_unconfirmed"
	case provider.IsFailure(callErr, provider.DeletionDisabled):
		state, reason = "failed", "provider_deletion_disabled"
	case callErr != nil && w.ResourceKind == provider.BareMetal && !provider.IsFailure(callErr, provider.OutcomeUnknown):
		reason = "power_submission_not_sent"
	case callErr != nil:
		reason = "submission_outcome_unknown"
	}
	if w.Action == "reboot" {
		_, observesReboot := client.(provider.RebootObserver)
		if callErr != nil || !observesReboot || !requestIDPattern.MatchString(requestID) {
			state, reason = "needs_review", "reboot_completion_requires_evidence"
		}
	}
	if w.Action == "delete" && state == "observing" && publicCloudProvider(scope.Provider) && scope.Provider != provider.AlibabaECS {
		_, observesDeletion := client.(provider.DeletionObserver)
		if !observesDeletion || !requestIDPattern.MatchString(requestID) {
			state, reason = "needs_review", "deletion_completion_requires_evidence"
		}
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	if callErr == nil && !observeNotBefore.IsZero() {
		return false, s.recordRedfishAcceptance(cleanup, task, observeNotBefore)
	}
	err = s.transition(cleanup, task, "applying", state, reason, requestID)
	return !terminal(state), err
}

func remotePreflightRetryable(err error) bool {
	return provider.IsFailure(err, provider.Transient) || provider.IsFailure(err, provider.Throttled) ||
		provider.IsFailure(err, provider.OutcomeUnknown)
}

func (s Store) observeReboot(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	observer, ok := client.(provider.RebootObserver)
	if !ok || w.Status != "observing" || w.ProviderRequestID == "" {
		return false, s.transition(ctx, task, w.Status, "needs_review", "reboot_completion_requires_evidence", "")
	}
	result, err := observer.ObserveReboot(ctx, scope, w.AssetID, w.ProviderRequestID)
	if err == nil {
		switch result {
		case provider.ActionSucceeded:
			return false, s.settleRebootObservation(ctx, task, w, "succeeded", "provider_reboot_confirmed")
		case provider.ActionFailed:
			return false, s.settleRebootObservation(ctx, task, w, "failed", "provider_reboot_failed")
		}
	}
	if task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.Unauthorized) ||
		provider.IsFailure(err, provider.Unsupported) || provider.IsFailure(err, provider.InvalidResponse) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "reboot_completion_requires_evidence", "")
	}
	return true, nil
}

func (s Store) observeDeletion(ctx context.Context, task mq.Task, w work, scope provider.Scope, observer provider.DeletionObserver) (bool, error) {
	result, err := observer.ObserveDeletion(ctx, scope, w.AssetID, w.ProviderRequestID)
	if err == nil {
		switch result {
		case provider.ActionSucceeded:
			return false, s.settleInstanceDeletion(ctx, task, w, "succeeded", "provider_deletion_confirmed")
		case provider.ActionFailed:
			return false, s.settleInstanceDeletion(ctx, task, w, "failed", "provider_deletion_failed")
		}
	}
	if task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) ||
		provider.IsFailure(err, provider.Unauthorized) || provider.IsFailure(err, provider.Unsupported) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "deletion_completion_requires_evidence", "")
	}
	return true, nil
}

func reached(action, status string) bool {
	switch strings.ToLower(status) {
	case "terminated":
		return action == "delete"
	case "active", "running":
		return action == "start"
	case "shutoff", "stopped":
		return action == "stop"
	}
	return false
}

func (s Store) endUnavailable(ctx context.Context, task mq.Task, w work) error {
	if w.Status == "queued" {
		return s.transition(ctx, task, w.Status, "failed", "dispatch_unavailable", "")
	}
	return s.transition(ctx, task, w.Status, "needs_review", "observation_unavailable", "")
}

func (s Store) prepare(ctx context.Context, task mq.Task, arm bool) (work, error) {
	return s.prepareMutation(ctx, task, arm, nil)
}

func checkOperationDispatchPolicy(ctx context.Context, tx *sql.Tx, w *work) error {
	if err := authorizeCapturedRollout(ctx, tx, w.ID); err != nil {
		return err
	}
	err := requireChangeTicket(ctx, tx, w.actor, w.Operation)
	if errors.Is(err, ErrTicketRequired) {
		return identity.ErrForbidden
	}
	return err
}

func (s Store) prepareMutation(ctx context.Context, task mq.Task, arm bool, preservedDisks *provider.PreservedDeletionDisks) (work, error) {
	if !arm {
		return s.prepareMutationOnce(ctx, task, false, preservedDisks)
	}
	ctx, cancel := context.WithTimeout(ctx, pgretry.QueryTimeout)
	defer cancel()
	var prepared work
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		var err error
		prepared, err = s.prepareMutationOnce(ctx, task, true, preservedDisks)
		return err
	})
	return prepared, err
}

func (s Store) prepareMutationOnce(ctx context.Context, task mq.Task, arm bool, preservedDisks *provider.PreservedDeletionDisks) (work, error) {
	w := work{queueTopic: task.Topic}
	var deferred bool
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		err := scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+",tenant_id,project_id,principal_id,ownership_revision,credential_revision,membership_revision,volume_revision FROM cmp_instance_operations WHERE operation_id=$1 FOR UPDATE", task.ID), &w.Operation,
			&w.actor.Tenant, &w.actor.Project, &w.actor.Principal, &w.ownership, &w.credential, &w.membership, &w.volumeRevision)
		if err != nil {
			return err
		}
		if w.actor.Tenant != task.TenantID || string(task.Payload) != task.ID {
			return mq.ErrLeaseLost
		}
		if (task.Topic == nodeDrainTopic) != (w.Action == drainNode && w.ResourceKind == provider.KubernetesCluster) {
			return ErrConflict
		}
		if (task.Topic == nodeSchedulingTopic) != (w.Action == setNodeScheduling && w.ResourceKind == provider.KubernetesCluster) {
			return ErrConflict
		}
		if (task.Topic == workloadRestartTopic) != (w.Action == restartWorkload && w.ResourceKind == provider.KubernetesCluster) {
			return ErrConflict
		}
		switch task.Topic {
		case databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic:
			if w.Action != recoverDatabaseInstance || w.ResourceKind != provider.DatabaseInstance {
				return ErrConflict
			}
		case databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic:
			if w.Action != createDatabaseBackup || w.ResourceKind != provider.DatabaseInstance {
				return ErrConflict
			}
		case bucketPublicAccessBlockTopic:
			if w.Action != enableBucketPublicAccessBlock || w.ResourceKind != provider.ObjectBucket {
				return ErrConflict
			}
		case cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic:
			if w.Action != recoverCacheInstance || w.ResourceKind != provider.CacheInstance {
				return ErrConflict
			}
		case cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic:
			if w.Action != createCacheBackup || w.ResourceKind != provider.CacheInstance {
				return ErrConflict
			}
		case dnsCNAMETopic, dnsMXTopic, dnsTXTTopic:
			switch w.Action {
			case createDNSRecord, setDNSRecordStatus, updateDNSRecord, deleteDNSRecord:
			default:
				return ErrConflict
			}
		case alibabaClassicListenerRenameTopic, alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic:
			if task.Topic != loadBalancerTaskTopic(w.Action, "alibaba-clb") {
				return ErrConflict
			}
		}
		if s.observationOnly && (arm || (w.Status != "applying" && w.Status != "observing")) {
			return mq.ErrLeaseLost
		}
		// 提交响应丢失后，已进入执行阶段的操作只能通过原有观测流程继续。
		if arm && w.Status != "queued" {
			return mq.ErrLeaseLost
		}
		if terminal(w.Status) {
			return nil
		}
		if (task.Topic == deletionObservationTopic || task.Topic == alibabaDeletionObservationTopic || task.Topic == huaweiDeletionObservationTopic) &&
			(arm || w.Action != "delete" || !reviewedInstanceObservation(w.Operation)) {
			return mq.ErrLeaseLost
		}
		if task.Topic == volumeObservationTopic && (arm || !volumeAction(w.Action) || !reviewedInstanceObservation(w.Operation)) {
			return mq.ErrLeaseLost
		}
		if task.Topic == tencentRetirementObservationTopic && (arm || w.Action != retireInstance || w.Status != "observing" ||
			(w.OutcomeReason != observationRestarted && w.OutcomeReason != observationQueueRestarted)) {
			return mq.ErrLeaseLost
		}
		if w.Status == "queued" {
			if err := checkOperationDispatchPolicy(ctx, tx, &w); err != nil {
				return err
			}
		}
		if err := checkOperationTarget(ctx, tx, &w); err != nil {
			return err
		}
		w.binding, err = identity.NewStore(tx).CloudAccountBinding(ctx, w.actor.Tenant, w.Account)
		if err != nil {
			return err
		}
		if task.Topic == alibabaDeletionObservationTopic && w.binding.Provider != provider.AlibabaECS {
			return mq.ErrLeaseLost
		}
		if task.Topic == huaweiDeletionObservationTopic && w.binding.Provider != provider.HuaweiECS {
			return mq.ErrLeaseLost
		}
		if task.Topic == tencentRetirementObservationTopic && w.binding.Provider != provider.TencentCVM {
			return mq.ErrLeaseLost
		}
		if arm {
			if (w.Action == "delete" && preservesDeletionDisks(w.binding.Provider)) != (preservedDisks != nil) {
				return ErrConflict
			}
			retryAt, allowed, err := takeDispatchBudget(ctx, tx, w)
			if err != nil {
				return err
			}
			if !allowed {
				deferred = true
				return deferOperation(ctx, tx, task, retryAt)
			}
			if preservedDisks != nil {
				if err := storeDeletionPreservation(ctx, tx, w, *preservedDisks); err != nil {
					return err
				}
			}
			if err := writeOperationTransition(ctx, tx, task.ID, "queued", "applying", "dispatch_recorded", "", operationEventWrite{dispatchRevision: s.dispatchRevision}); err != nil {
				return err
			}
			if w.Action == "create" {
				if _, err := tx.ExecContext(ctx, "UPDATE cmp_instance_launches SET dispatch_started_at=clock_timestamp() WHERE operation_id=$1", w.ID); err != nil {
					return err
				}
			}
			w.Status = "applying"
		}
		return nil
	})
	if err == nil && deferred {
		return w, errDispatchDeferred
	}
	if err == nil && arm && s.readBudget != nil {
		s.readBudget.dispatchArmed = true
	}
	return w, err
}

func checkOperationTarget(ctx context.Context, tx *sql.Tx, w *work) error {
	if reviewedInstanceObservation(w.Operation) {
		return checkInstanceObservation(ctx, tx, w)
	}
	if w.ResourceKind == provider.BareMetal {
		return checkBareMetalPower(ctx, tx, w)
	}
	if w.Action == retireInstance {
		return checkInstanceRetirement(ctx, tx, w)
	}
	if w.Action == scaleWorkload {
		_, err := checkWorkloadScale(ctx, tx, w)
		return err
	}
	if w.Action == restartWorkload {
		_, err := checkWorkloadRestart(ctx, tx, w)
		return err
	}
	if w.Action == setNodeScheduling {
		return checkNodeScheduling(ctx, tx, w)
	}
	if w.Action == drainNode {
		return checkNodeDrain(ctx, tx, w)
	}
	if w.Action == "create" {
		return checkLaunch(ctx, tx, w, w.Status == "queued" || w.Status == "awaiting_approval")
	}
	if w.Action == copyImage {
		return checkImageCopy(ctx, tx, w)
	}
	if isNetworkDeletion(w.Action) {
		return checkNetworkDeletion(ctx, tx, w)
	}
	if w.Action == deleteImage {
		_, err := checkImageDeletion(ctx, tx, *w)
		return err
	}
	if w.Action == deleteSnapshot || w.Action == rollbackSnapshot {
		return checkSnapshotMutation(ctx, tx, w)
	}
	if w.Action == createVolume {
		return checkVolumeCreation(ctx, tx, w)
	}
	if w.Action == restoreSnapshot {
		return checkSnapshotRestore(ctx, tx, w)
	}
	if isResourceCreation(w.Action) {
		return checkNetworkIntent(ctx, tx, w, w.Status == "queued" || w.Status == "awaiting_approval")
	}
	if w.Action == revokeSecurityRule {
		return checkSecurityRuleRevocation(ctx, tx, w)
	}
	if w.Action == releaseElasticIP || isElasticIPBinding(w.Action) {
		return checkElasticIPChange(ctx, tx, w)
	}
	if w.Action == setLoadBalancerBackendWeight {
		_, err := checkLoadBalancerBackendWeight(ctx, tx, w)
		return err
	}
	if w.Action == detachLoadBalancerBackend {
		_, err := checkLoadBalancerBackendDetach(ctx, tx, w)
		return err
	}
	if w.Action == attachLoadBalancerBackend {
		_, err := checkLoadBalancerBackendAttach(ctx, tx, w)
		return err
	}
	if w.Action == createDNSRecord {
		_, err := checkDNSRecordCreation(ctx, tx, w)
		return err
	}
	if w.Action == deleteDNSRecord {
		_, err := checkDNSRecordDeletion(ctx, tx, w)
		return err
	}
	if w.Action == updateDNSRecord {
		_, err := checkDNSRecordUpdate(ctx, tx, w)
		return err
	}
	if w.Action == setDNSRecordStatus {
		_, err := checkDNSRecordStatus(ctx, tx, w)
		return err
	}
	if isLoadBalancerRename(w.Action) {
		return checkLoadBalancerRename(ctx, tx, w)
	}
	if w.Action == renameCacheInstance {
		return checkCacheRename(ctx, tx, w)
	}
	if w.Action == createDatabaseBackup {
		return checkDatabaseBackup(ctx, tx, w)
	}
	if w.Action == createCacheBackup {
		return checkCacheBackup(ctx, tx, w)
	}
	if w.Action == releaseVolume {
		return checkVolumeRelease(ctx, tx, w)
	}
	if w.Action == enableBucketEncryption {
		_, err := checkBucketEncryption(ctx, tx, w)
		return err
	}
	if w.Action == enableBucketPublicAccessBlock {
		if w.queueTopic != "" && w.queueTopic != bucketPublicAccessBlockTopic {
			return ErrConflict
		}
		_, err := checkBucketPublicAccessBlock(ctx, tx, w)
		return err
	}
	if w.Action == setBucketVersioning {
		_, err := checkBucketVersioning(ctx, tx, w)
		return err
	}
	if w.Action == resizeInstance {
		return checkInstanceResize(ctx, tx, w)
	}
	if w.Action == resizeVolume {
		return checkVolumeResize(ctx, tx, w)
	}
	if w.Action == renameDatabaseInstance {
		return checkDatabaseRename(ctx, tx, w)
	}
	if w.Action == recoverCacheInstance {
		return checkCacheRecovery(ctx, tx, w)
	}
	if w.Action == recoverDatabaseInstance {
		return checkDatabaseRecovery(ctx, tx, w)
	}
	resolve := inventory.ResolveInstanceMutation
	if w.Action == "delete" && w.Status != "queued" && w.Status != "awaiting_approval" {
		resolve = inventory.ResolveInstanceObservation
	}
	target, err := resolve(ctx, tx, w.actor, w.Account, w.Region, w.AssetID)
	if err != nil {
		return err
	}
	if target.CredentialRevision != w.credential || target.MembershipRevision != w.membership || target.OwnershipRevision != w.ownership {
		return identity.ErrAccountStale
	}
	if !supportsInstanceAction(target.Provider, w.Action) {
		return ErrConflict
	}
	if (w.Status == "queued" || w.Status == "awaiting_approval") && (w.Action == "start" || w.Action == "stop" || w.queueTopic == powerCorrectionTopic) {
		if err := checkPowerCorrectionFence(ctx, tx, w); err != nil {
			return err
		}
	}
	if w.Status == "queued" && publicCloudProvider(target.Provider) {
		if err := checkDispatchApproval(ctx, tx, w, false); err != nil {
			return err
		}
	}
	if w.Status == "queued" || w.Status == "awaiting_approval" {
		if err := checkInstanceMutationProtection(ctx, tx, target.ScopeID, w.AssetID, w.Action); err != nil {
			return err
		}
	}
	if volumeAction(w.Action) {
		_, err := resolveOperationVolume(ctx, tx, w.actor, Input{Account: w.Account, Region: w.Region, Action: w.Action,
			VolumeID: w.VolumeID, Device: w.Device, VolumeRevision: w.volumeRevision}, target.Provider, w.Status == "queued" || w.Status == "awaiting_approval")
		return err
	}
	return nil
}

func (s Store) withLease(ctx context.Context, task mq.Task, fn func(*sql.Tx) error) error {
	if s.readBudget != nil && s.readBudget.blocked != nil {
		return s.readBudget.blocked
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		var expiry time.Time
		err := tx.QueryRowContext(ctx, `WITH locked AS MATERIALIZED (
			SELECT lease_until FROM cmp_operation_tasks WHERE (id,tenant_id,lease_owner)=($1,$2,$3)
				AND status='leased' AND lease_until>clock_timestamp() FOR UPDATE
		) SELECT lease_until FROM locked WHERE lease_until>clock_timestamp()`,
			task.ID, task.TenantID, task.LeaseOwner).Scan(&expiry)
		if errors.Is(err, sql.ErrNoRows) {
			return mq.ErrLeaseLost
		}
		if err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp() < $1`, expiry).Scan(&active); err != nil {
			return err
		}
		if !active {
			return mq.ErrLeaseLost
		}
		return nil
	})
}

var requestIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)

func (s Store) transition(ctx context.Context, task mq.Task, from, to, reason, requestID string) error {
	return s.transitionWithEvent(ctx, task, from, to, reason, requestID, operationEventWrite{})
}

func (s Store) transitionWithEvent(ctx context.Context, task mq.Task, from, to, reason, requestID string, event operationEventWrite) error {
	if !requestIDPattern.MatchString(requestID) {
		requestID = ""
	}
	return s.recordWorkerResult(ctx, task, workerResult{status: to, reason: reason, requestID: requestID}, func(ctx context.Context, tx *sql.Tx) error {
		return writeOperationTransition(ctx, tx, task.ID, from, to, reason, requestID, event)
	})
}

func writeTransition(ctx context.Context, tx *sql.Tx, id, from, to, reason, requestID string) error {
	return writeOperationTransition(ctx, tx, id, from, to, reason, requestID, operationEventWrite{})
}

func writeOperationTransition(ctx context.Context, tx *sql.Tx, id, from, to, reason, requestID string, event operationEventWrite) error {
	var action string
	err := tx.QueryRowContext(ctx, `UPDATE cmp_instance_operations SET status=$3,outcome_reason=$4,
		provider_request_id=COALESCE(NULLIF($5,''),provider_request_id),updated_at=statement_timestamp()
		WHERE operation_id=$1 AND status=$2 RETURNING action`, id, from, to, reason, requestID).Scan(&action)
	if errors.Is(err, sql.ErrNoRows) {
		return mq.ErrLeaseLost
	}
	if isApprovalDeadlineError(err) {
		return ErrApprovalExpired
	}
	if isTicketGuardError(err) {
		if from == "awaiting_approval" {
			return ErrTicketRequired
		}
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	if err := recordOperationEvent(ctx, tx, id, to, event); err != nil {
		return err
	}
	if to == "failed" {
		if action == createImage || action == copyImage {
			return releaseImageSource(ctx, tx, action, id)
		}
		_, err = tx.ExecContext(ctx, `UPDATE cmp_instance_launches SET released_at=statement_timestamp()
			WHERE operation_id=$1 AND released_at IS NULL`, id)
	}
	return err
}
