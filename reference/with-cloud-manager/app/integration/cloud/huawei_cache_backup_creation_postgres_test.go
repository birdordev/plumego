package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceHuaweiCacheBackupCreation(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	fixture := &huaweiCacheBackupCreationFixture{cacheRenameFixture: &cacheRenameFixture{cacheFixture: cacheFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
		id:                 "70000000-0000-4000-8000-000000000019", product: provider.HuaweiDCS,
	}}}
	seedCacheRename(t, db, fixture.cacheRenameFixture)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewTLSServer(api)
	t.Cleanup(local.Close)
	store := operations.NewStore(db)
	var enabled atomic.Bool
	startHuaweiCacheBackupWorker(t, store, fixture, transport, &enabled)

	body, err := json.Marshal(operations.CacheBackupInput{Account: fixture.vendor, Region: fixture.region, AssetID: fixture.id})
	if err != nil {
		t.Fatal(err)
	}
	submit := func(project, key, match string, status int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, cacheRenameBase+project+"/caches/backups", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+cacheRenameActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", match)
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("cache backup submission status=%d, expected %d: %s", res.Code, status, res.Body)
		}
		var op operations.Operation
		if status == http.StatusAccepted {
			testsupport.DecodeProjectData(t, res, &op)
			if op.Action != "create-cache-backup" || op.ResourceKind != provider.CacheInstance ||
				res.Header().Get("Location") != cacheRenameBase+project+"/operations/"+op.ID {
				t.Fatalf("incorrect backup receipt: %+v", op)
			}
		}
		return op
	}
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, cacheRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, cacheRenameActor, op.ID, state, true)
	}
	submit("other", "wrong-project", `"1"`, http.StatusForbidden)
	submit("project", "stale", `"2"`, http.StatusPreconditionFailed)
	disabled := submit("project", "disabled", `"1"`, http.StatusAccepted)
	if _, err := store.Approve(ctx, cacheRenameActor, scope, disabled.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester was allowed to approve: %v", err)
	}
	approve(disabled)
	if op := wait(disabled, "failed"); op.OutcomeReason != "cache_backup_disabled" || fixture.writes.Load() != 0 {
		t.Fatalf("disabled backup sent a write: %+v", op)
	}

	enabled.Store(true)
	fixture.single.Store(true)
	single := submit("project", "single", `"1"`, http.StatusAccepted)
	approve(single)
	if op := wait(single, "failed"); op.OutcomeReason != "cache_backup_preconditions_unconfirmed" || fixture.writes.Load() != 0 {
		t.Fatalf("single instance sent a write: %+v", op)
	}
	fixture.single.Store(false)
	first := submitCacheBackupCLI(t, local, body)
	if replay := submit("project", "first", `"1"`, http.StatusAccepted); replay.ID != first.ID {
		t.Fatalf("backup replay changed operation ID: %+v", replay)
	}
	submit("project", "overlap", `"1"`, http.StatusConflict)
	transfer := inventory.OwnershipTransfer{Account: fixture.vendor, Region: fixture.region, Kind: provider.CacheInstance,
		AssetID: fixture.id, TargetProject: "other"}
	if _, err := inventory.NewStore(db).TransferOwnership(ctx, cacheRenameActor, scope, 1, transfer); !errors.Is(err, identity.ErrAccountConflict) {
		t.Fatalf("an active backup did not reserve the source: %v", err)
	}
	approve(first)
	first = wait(first, "succeeded")
	if first.ProviderRequestID != fixture.last.Load().ID || fixture.writes.Load() != 1 {
		t.Fatalf("incorrect backup receipt or write count: %+v", first)
	}
	checkConfirmedCacheBackup(t, api, first, fixture)

	fixture.dropReply.Store(true)
	fixture.ambiguous.Store(true)
	lost := submit("project", "lost-receipt", `"1"`, http.StatusAccepted)
	approve(lost)
	lost = wait(lost, "needs_review")
	if lost.ProviderRequestID != "" || fixture.writes.Load() != 2 || lost.OutcomeReason != "cache_backup_requires_evidence" {
		t.Fatalf("ambiguous backup readback did not stop: %+v", lost)
	}
	if _, err := store.Resolve(ctx, cacheRenameReviewer, scope, lost.ID, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/unverified-backup",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed readback: %v", err)
	}
	fixture.ambiguous.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, lost.ID)
	lost = wait(lost, "succeeded")
	checkConfirmedCacheBackup(t, api, lost, fixture)
	if fixture.writes.Load() != 2 || lost.ProviderRequestID != "" {
		t.Fatalf("read-only recovery repeated or invented a receipt: %+v", lost)
	}

	var applying, succeeds, notifications int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying'),
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='succeeded'),
		(SELECT count(*) FROM cmp_operation_event_outbox JOIN cmp_instance_operation_events ON sequence=event_id
			WHERE operation_id=$1 AND event_type='cache-instance.operation.succeeded')`, lost.ID).Scan(&applying, &succeeds, &notifications); err != nil ||
		applying != 1 || succeeds != 1 || notifications != 1 {
		t.Fatalf("inconsistent backup events: applying=%d succeeded=%d notifications=%d error=%v", applying, succeeds, notifications, err)
	}
}

func submitCacheBackupCLI(t *testing.T, server *httptest.Server, body []byte) operations.Operation {
	t.Helper()
	var output bytes.Buffer
	args := []string{"create-cache-backup", "tenant", "project", "--idempotency-key", "first", "--if-match", "1"}
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, cacheRenameActor, bytes.NewReader(body), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var op operations.Operation
	if err := json.Unmarshal(output.Bytes(), &op); err != nil || op.ID == "" || op.Status != "awaiting_approval" {
		t.Fatalf("invalid CLI backup receipt: %+v %v", op, err)
	}
	return op
}

func checkConfirmedCacheBackup(t *testing.T, api http.Handler, op operations.Operation, f *huaweiCacheBackupCreationFixture) {
	t.Helper()
	if op.OutcomeReason != "cache_backup_observed" || op.CacheBackupIntent == nil ||
		op.CacheBackupIntent.BackupID != f.last.Load().ID || op.CacheBackupIntent.OwnershipRevision != 1 {
		t.Fatalf("backup lacks verified native evidence: %+v", op)
	}
	path := cacheRenameBase + "project/operations/" + op.ID
	res := scheduleResponse(t, api, http.MethodGet, path, cacheRenameActor, "", "", http.StatusOK)
	if strings.Contains(res.Body.String(), f.last.Load().Marker) {
		t.Fatal("operation details exposed the private correlation marker")
	}
}

func startHuaweiCacheBackupWorker(t *testing.T, store operations.Store, f *huaweiCacheBackupCreationFixture, transport http.RoundTripper, enabled *atomic.Bool) {
	t.Helper()
	worker, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			cfg := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, ProjectID: fixtureHuaweiProject,
				IAMToken: fixtureHuaweiIAM, AllowCacheBackup: enabled.Load()}
			client, err := publiccloud.Connect(ctx, binding.Provider, cfg, transport)
			if err != nil {
				return nil, err
			}
			if client.Identity() != binding.RemoteIdentity {
				return nil, identity.ErrForbidden
			}
			return client.InstanceOperator(), nil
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
			t.Error("cache backup worker did not stop")
		}
	})
}
