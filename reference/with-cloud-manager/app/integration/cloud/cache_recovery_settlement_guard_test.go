package cloudtest

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceCacheRecoveryRejectsSettlementDrift(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), dbtest.Open(t)
	f := &cacheCloneFixture{cacheFixture: cacheFixture{vpcCreationFixture: vpcCreationFixture{
		vendor: provider.TencentCVM, account: "100000012345", region: "ap-guangzhou"}, id: "crs-fixture", product: provider.TencentRedis},
		placement: provider.CacheRecoveryPlacement{VPC: "vpc-isolated", Subnet: "subnet-isolated", SecurityGroup: "sg-isolated", Zone: "ap-guangzhou-3"}}
	seedCacheRecovery(t, db, &f.cacheFixture, f.placement)
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	input := operations.CacheRecoveryInput{Account: f.vendor, Region: f.region, CacheRecovery: provider.CacheRecovery{
		SourceID: f.id, BackupID: tencentFixtureBackupID, Name: "isolated-cache", CacheRecoveryPlacement: f.placement}}
	op, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "cache-recovery-settlement-drift", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, cacheRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	remote := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	var drift, enabled atomic.Bool
	enabled.Store(true)
	transport := tlsEvidenceWire(func(r *http.Request) (*http.Response, error) {
		response, err := remote.RoundTrip(r)
		if err != nil || response.StatusCode != http.StatusOK || r.Header.Get("X-TC-Action") != "DescribeSSLStatus" || !drift.CompareAndSwap(false, true) {
			return response, err
		}
		_, err = db.ExecContext(r.Context(), `UPDATE cmp_cache_recovery_intents SET spec=jsonb_set(spec,'{backup_id}',to_jsonb($2::text))
			WHERE operation_id=$1`, op.ID, "changed-backup")
		if err != nil {
			return nil, errors.Join(err, response.Body.Close())
		}
		return response, nil
	})
	startTencentCacheRecoveryWorker(t, store, f, transport, &enabled)
	held := waitCacheRecoveryState(t, db, store, scope, op.ID, "needs_review")
	if !drift.Load() || f.writes.Load() != 1 || held.OutcomeReason != "cache_recovery_requires_evidence" {
		t.Fatalf("本地意图变化后仍接受了云端读回 %+v", held)
	}
	var unregistered bool
	err = db.QueryRowContext(ctx, `SELECT i.registered_scope_id IS NULL AND NOT EXISTS (
		SELECT FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='succeeded')
		FROM cmp_cache_recovery_intents AS i WHERE i.operation_id=$1`, op.ID).Scan(&unregistered)
	if err != nil || !unregistered {
		t.Fatalf("待复核的恢复已登记或发布成功 %t %v", unregistered, err)
	}
	pitrExec(t, db, `UPDATE cmp_cache_recovery_intents SET spec=jsonb_set(spec,'{backup_id}',to_jsonb($2::text))
		WHERE operation_id=$1`, op.ID, tencentFixtureBackupID)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, op.ID)
	settled := waitCacheRecoveryState(t, db, store, scope, op.ID, "succeeded")
	if settled.CacheRecoveryIntent == nil || settled.CacheRecoveryIntent.TargetID != f.last.Load().id || f.writes.Load() != 1 {
		t.Fatalf("恢复批准意图后未能只读结案 %+v", settled)
	}
}
