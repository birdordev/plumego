package cloudtest

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func TestAcceptancePublicCloudWorkloadHPAEvidence(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadHPAEvidence(t, cluster)
		})
	}
}

func testPublicCloudWorkloadHPAEvidence(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-hpa-preflight-operator-token", "fixture-hpa-preflight-reviewer-token"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_memberships SET role='admin' WHERE principal_id='operator'"); err != nil {
		t.Fatal(err)
	}
	kube := &scaleFixture{}
	kube.mode.Store(scaleFixtureHPATarget)
	collector := &workloadFixture{mutation: func(w http.ResponseWriter, r *http.Request) bool { return kube.serve(t, w, r) }}
	scan, refresh, _, _, credentials := prepareWorkloadFixture(t, db, cluster, collector)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	writer := credentials.Config
	writer.Token = scaleFixtureBearer
	snapshot, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, inventory.ClusterSnapshotQuery{
		Tenant: "tenant", Project: "project", Account: cluster.vendor, Region: cluster.region, ID: cluster.id, Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	input := operations.WorkloadScaleInput{Account: cluster.vendor, Region: cluster.region, AssetID: cluster.id, Snapshot: snapshot.Snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: "Deployment", Name: "billing"}, Replicas: new(4)}
	revision := strings.Repeat("a", 40)
	store := operations.NewStore(db).WithDispatchRevision(revision)
	op, err := store.SubmitWorkloadScale(ctx, actor, scope, "hpa-preflight-evidence", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, reviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	worker, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorkerWithWorkloadScale(worker, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return nil, errors.New("unexpected instance operator connection")
		}, func(_ context.Context, binding identity.CloudAccountBinding, region, id string, dispatch bool) (provider.WorkloadScaler, error) {
			if binding.RemoteIdentity != cluster.remoteIdentity() || region != cluster.region || id != cluster.id {
				return nil, identity.ErrForbidden
			}
			if !dispatch {
				return nil, errors.New("HPA-rejected operation must not start observation")
			}
			return kubernetes.NewScaleClient(credentials.Config, &kubernetes.ScaleWriterConfig{Config: writer, MaxReplicas: 8})
		})
	}()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	assertWorkloadScalePreflightRejected(t, db, kube, op.ID, operations.WorkloadScaleManagedByHPA)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/tenants/tenant/projects/project/operations/" + op.ID + "/events"
	var first, second, after operations.EventPage
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, app, http.MethodGet, path+"?limit=2", actor, "", "", nil, http.StatusOK), &first)
	if !first.HasMore || len(first.Events) != 2 || first.Events[0].Status != "awaiting_approval" || first.Events[1].Status != "queued" ||
		first.Events[0].PreflightEvidence != nil || first.Events[1].PreflightEvidence != nil {
		t.Fatalf("unexpected approval event history: %+v", first)
	}
	readAfter := func(event operations.OperationEvent, page *operations.EventPage) {
		t.Helper()
		query := "?after=" + strconv.FormatInt(event.Sequence, 10) + "&after_fingerprint=" + event.CursorFingerprint
		testsupport.DecodeProjectData(t, workloadScaleHTTP(t, app, http.MethodGet, path+query, actor, "", "", nil, http.StatusOK), page)
		if page.VerifiedAfterFingerprint != event.CursorFingerprint {
			t.Fatal("event anchor was not verified")
		}
	}
	readAfter(first.Events[1], &second)
	if second.HasMore || len(second.Events) != 1 {
		t.Fatalf("unexpected terminal event page: %+v", second)
	}
	final := second.Events[0]
	if final.Status != "failed" || final.DispatchWorkerRevision != "" || final.CursorFingerprint != final.CursorFingerprintFor(op.ID) ||
		final.PreflightEvidence == nil || final.PreflightEvidence.OutcomeReason != operations.WorkloadScaleManagedByHPA ||
		final.PreflightEvidence.WorkerRevision != revision {
		t.Fatalf("terminal HPA event omitted its preflight evidence: %+v", final)
	}
	readAfter(final, &after)
	if len(after.Events) != 0 || after.NextAfter != final.Sequence {
		t.Fatalf("terminal cursor should return an empty continuation: %+v", after)
	}
}
