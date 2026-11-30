package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptancePriorityInstanceRetirement(t *testing.T) {
	for _, f := range []*priorityRetirementFixture{
		{vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, region: "cn-hangzhou", account: "1000000000000002"},
			instance: "i-retirefixture", disk: "d-rootfixture", zone: "cn-hangzhou-a"},
		{vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, region: "cn-north-4", account: "1234567890abcdef1234567890abcdef"},
			instance: "90eea036-a806-474b-956e-485343e1a891", disk: "287b09ee-2373-4fea-a43c-d3ed9acd9c43", zone: "cn-north-4a"},
	} {
		t.Run(f.vendor, func(t *testing.T) {
			t.Parallel()
			testPriorityInstanceRetirement(t, f)
		})
	}
}

func testPriorityInstanceRetirement(t *testing.T, f *priorityRetirementFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: f.disk, id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), retirementRequester, retirementReviewer)
	retirementFixtureExec(t, db, `UPDATE cmp_memberships SET role='admin' WHERE principal_id='operator'`)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serveRetirement(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	path, command := priorityRetirementProfile(t, f)
	for _, kind := range []string{"instance", "volume"} {
		if err := cloud.RunPublicCloud(ctx, db, []string{command, "tenant", f.vendor, f.region, kind}, f.vendor, path, transport); err != nil {
			t.Fatalf("scan %s: %v", kind, err)
		}
	}
	store := operations.NewStore(db)
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	var loseCommit atomic.Bool
	workerTransport := pitrPowerTransport(func(r *http.Request) (*http.Response, error) {
		response, err := transport.RoundTrip(r)
		if err == nil && loseCommit.Swap(false) {
			fault.armed.Store(true)
		}
		return response, err
	})
	worker, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- operations.NewStore(workerDB).RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return cloud.ConnectPublicCloudOperator(ctx, binding, path, workerTransport)
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("retirement worker did not stop")
		}
	})

	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var out bytes.Buffer
	args := []string{"preview-retire", "tenant", "project", "--account", f.vendor, "--region", f.region, "--asset-id", f.instance}
	if err := commands.RunOperationsClient(ctx, args, server.URL, retirementRequester, nil, &out, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var preview operations.InstanceRetirementPreview
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || preview.SystemDiskID != f.disk || preview.OwnershipRevision != 1 {
		t.Fatalf("preview did not resolve the reverse attachment from inventory: %s %v", out.String(), err)
	}
	if _, err := store.PreviewInstanceRetirement(ctx, retirementRequester, identity.Scope{Tenant: "tenant", Project: "other"},
		f.vendor, f.region, f.instance); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("other project could read a retirement target: %v", err)
	}

	input := operations.InstanceRetirementInput{Account: f.vendor, Region: f.region, AssetID: f.instance,
		SystemDiskID: preview.SystemDiskID, ConfirmID: f.instance}
	submit := func(key string) operations.Operation {
		t.Helper()
		op, err := store.SubmitInstanceRetirement(ctx, retirementRequester, scope, key, preview.OwnershipRevision, input)
		if err != nil || op.Status != "awaiting_approval" {
			t.Fatalf("submit retirement %s: %+v %v", key, op, err)
		}
		return op
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, retirementReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	f.unsafeDisk.Store(true)
	invalid := submit("unsafe-retirement")
	approve(invalid)
	waitFixturePower(t, db, store, scope, retirementRequester, invalid.ID, "failed", true)
	if f.writes.Load() != 0 {
		t.Fatal("unsafe disk policy allowed a write")
	}
	f.unsafeDisk.Store(false)
	if f.vendor == provider.AlibabaECS {
		f.statusDenied.Store(true)
		denied := submit("status-permission-denied")
		approve(denied)
		failure := waitFixturePower(t, db, store, scope, retirementRequester, denied.ID, "failed", true)
		if f.writes.Load() != 0 || failure.OutcomeReason != "instance_retirement_preflight_unavailable" {
			t.Fatalf("status authorization failure permitted dispatch: %+v", failure)
		}
		f.statusDenied.Store(false)
	}
	op := submit("safe-retirement")
	if replay := submit("safe-retirement"); replay.ID != op.ID {
		t.Fatal("replay queued another retirement")
	}
	if f.writes.Load() != 0 {
		t.Fatal("unapproved retirement reached the provider")
	}
	approve(op)
	waitRetirementRound(t, db, op.ID, 1, 0)
	waitRetirementRound(t, db, op.ID, 2, 0)
	f.diskAbsent.Store(true)
	firstAbsence := 3
	if f.vendor == provider.AlibabaECS {
		f.statusStillVisible.Store(true)
		waitRetirementRound(t, db, op.ID, firstAbsence, 0)
		assertLegacyRetirementCannotSettle(t, db, op.ID, firstAbsence)
		retirementFixtureExec(t, db, `UPDATE cmp_instance_retirement_intents
			SET absence_observations=1,last_absence_attempt=$2 WHERE operation_id=$1`, op.ID, firstAbsence)
		f.statusStillVisible.Store(false)
		firstAbsence++
	}
	waitRetirementRound(t, db, op.ID, firstAbsence, 1)
	if f.vendor == provider.AlibabaECS {
		assertLegacyRetirementCannotSettle(t, db, op.ID, firstAbsence)
	}
	f.limited.Store(true)
	waitRetirementRound(t, db, op.ID, firstAbsence+1, 0)
	f.limited.Store(false)
	f.badEvidence.Store(true)
	loseCommit.Store(true)
	elapseOperationCooldown(t, db, op.ID)
	review := waitFixturePower(t, db, store, scope, retirementRequester, op.ID, "needs_review", true)
	waitPITRDone(t, db, op.ID)
	if !fault.replyLost.Swap(false) {
		t.Fatal("review commit reply was not lost")
	}
	if review.ProviderRequestID != priorityRetirementReceipt || f.writes.Load() != 1 {
		t.Fatal("invalid absence evidence lost the receipt or repeated dispatch")
	}
	f.badEvidence.Store(false)
	retryRetirementObservation(t, store, scope, op.ID, operations.ObservationRetry{EvidenceRef: "fixture/approved-protocol-recheck"})
	waitRetirementRound(t, db, op.ID, 1, 1)
	assets := inventory.NewStore(db)
	var previousScan inventory.Claim
	if f.vendor == provider.HuaweiECS {
		previousScan, err = assets.Claim(ctx, inventory.Key{Tenant: scope.Tenant, Account: f.vendor, Region: f.region, Kind: provider.Volume}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
	}
	loseCommit.Store(true)
	result := waitFixturePower(t, db, store, scope, retirementRequester, op.ID, "succeeded", true)
	waitPITRDone(t, db, op.ID)
	if !fault.replyLost.Load() {
		t.Fatal("success commit reply was not lost")
	}
	if result.ProviderRequestID != priorityRetirementReceipt || f.writes.Load() != 1 {
		t.Fatalf("receipt or single-dispatch guarantee violated: %s writes=%d", result.ProviderRequestID, f.writes.Load())
	}
	var deleted, diskRemoved bool
	var reservations, delivered int
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT deletion_confirmed_at IS NOT NULL FROM cmp_inventory_objects WHERE external_id=$1),
		(SELECT removed_at IS NOT NULL FROM cmp_inventory_objects WHERE external_id=$3),
		(SELECT count(*) FROM cmp_instance_retirement_reservations WHERE operation_id=$2),
		(SELECT count(*) FROM cmp_operation_event_outbox AS box JOIN cmp_instance_operation_events AS e ON e.event_id=box.sequence
			WHERE e.operation_id=$2 AND box.event_type='instance.operation.succeeded')`, f.instance, op.ID, f.disk).
		Scan(&deleted, &diskRemoved, &reservations, &delivered)
	if err != nil || !deleted || diskRemoved != (f.vendor == provider.HuaweiECS) || reservations != 0 || delivered != 1 {
		t.Fatalf("retirement settlement: instance deleted=%t disk removed=%t reservations=%d delivered=%d error=%v", deleted, diskRemoved, reservations, delivered, err)
	}
	if f.vendor == provider.HuaweiECS {
		late := managedDiscovery(func(context.Context, string) (provider.Page, error) {
			return provider.Page{Objects: []provider.Object{{ID: f.disk, Status: "in-use"}}}, nil
		})
		if _, _, err := assets.ScanPage(ctx, previousScan, late); !errors.Is(err, inventory.ErrStale) {
			t.Fatalf("an old volume scan could restore the retired system disk: %v", err)
		}
	}
}

func assertLegacyRetirementCannotSettle(t *testing.T, db *sql.DB, id string, attempt int) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_instance_retirement_intents
		SET absence_observations=0,last_absence_attempt=0 WHERE operation_id=$1`, id); err != nil {
		t.Fatal(errors.Join(err, tx.Rollback()))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cmp_instance_retirement_intents
		SET absence_observations=2,last_absence_attempt=$2 WHERE operation_id=$1`, id, attempt); err != nil {
		t.Fatal(errors.Join(err, tx.Rollback()))
	}
	var settled string
	err = tx.QueryRowContext(ctx, `UPDATE cmp_instance_operations SET status='succeeded',outcome_reason='instance_retirement_observed'
		WHERE operation_id=$1 AND status='observing' RETURNING operation_id`, id).Scan(&settled)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("legacy retirement could settle without scoped status evidence: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func priorityRetirementProfile(t *testing.T, f *priorityRetirementFixture) (string, string) {
	t.Helper()
	profile := cloud.PublicCloudProfile{Ref: "fixture/snapshot-delete", Config: publiccloud.Config{
		AccountID: f.account, Regions: []string{f.region}, AllowInstanceRetirement: true,
	}}
	command := "scan-alibaba"
	if f.vendor == provider.HuaweiECS {
		profile.ProjectID, profile.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
		command = "scan-huawei"
	} else {
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path, command
}

func retirementFixtureExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
