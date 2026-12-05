package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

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
	if w.Action == setCronJobSuspension {
		return checkCronJobSuspension(ctx, tx, w)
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
	if w.Action == setLoadBalancerTLSPolicy {
		return checkLoadBalancerTLSPolicy(ctx, tx, w)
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
