package cloudtest

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudWorkloadScalePreflight(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadScalePreflight(t, cluster)
		})
	}
}

func testPublicCloudWorkloadScalePreflight(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-scale-preview-admin-token", "fixture-scale-preview-reviewer-token"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_memberships SET role='admin' WHERE principal_id='operator'"); err != nil {
		t.Fatal(err)
	}
	kube := &scaleFixture{}
	var reviews, reviewMode atomic.Int32
	collector := &workloadFixture{mutation: func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
			return kube.serve(t, w, r)
		}
		reviews.Add(1)
		writeWorkloadScaleAccessReview(t, w, r, func(attributes map[string]string, status map[string]any) {
			switch reviewMode.Load() {
			case 1:
				status["allowed"], status["denied"], status["reason"] = false, true, workloadValue
			case 2:
				attributes["name"] = "payments"
			case 3:
				status["evaluationError"] = workloadValue
			case 4:
				if _, err := db.ExecContext(r.Context(), "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1"); err != nil {
					t.Error(err)
				}
			}
		})
		return true
	}}
	scan, refresh, profilePath, readerPath, credentials := prepareWorkloadFixture(t, db, cluster, collector)
	if err := db.QueryRowContext(ctx, "UPDATE cmp_cloud_accounts SET mode='read_only' RETURNING credential_revision").Scan(&credentials.CredentialRevision); err != nil {
		t.Fatal(err)
	}
	saveWorkloadProfile(t, readerPath, credentials)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writerPath, profiles := filepath.Join(dir, "writer.json"), filepath.Join(dir, "worker.json")
	credentials.Token = scaleFixtureBearer
	saveWorkloadProfile(t, writerPath, cloud.WorkloadScaleProfile{ClusterWorkloadProfile: credentials, MaxReplicas: 8})
	saveWorkloadProfile(t, profiles, map[string]string{workloadRef: profilePath})
	saveWorkloadProfile(t, profilePath, cloud.PublicCloudProfile{Ref: workloadRef,
		KubernetesWorkloads:       map[string]string{cluster.region + "/" + cluster.id: readerPath},
		KubernetesWorkloadWriters: map[string]string{cluster.region + "/" + cluster.id: writerPath}})
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	snapshot, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, inventory.ClusterSnapshotQuery{
		Tenant: scope.Tenant, Project: scope.Project, Account: cluster.vendor, Region: cluster.region, ID: cluster.id, Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := struct {
		operations.WorkloadScaleInput
		OwnershipRevision int64 `json:"ownership_revision"`
	}{operations.WorkloadScaleInput{Account: cluster.vendor, Region: cluster.region, AssetID: cluster.id, Snapshot: snapshot.Snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: "Deployment", Name: "billing"}, Replicas: new(4)}, credentials.CredentialRevision}
	store := operations.NewStore(db)
	run := func(project identity.Scope, token string) (string, error) {
		var output bytes.Buffer
		err := cloud.RunWorkloadScalePreflight(ctx, store, project, token, profiles, workloadScaleBody(t, input), &output)
		return output.String(), err
	}
	wrong := identity.Scope{Tenant: scope.Tenant, Project: "other"}
	for _, deny := range []struct {
		scope identity.Scope
		token string
	}{{wrong, actor}, {scope, reviewer}} {
		if got, err := run(deny.scope, deny.token); err == nil || got != "" || reviews.Load() != 0 {
			t.Fatal("unauthorized preflight reached Kubernetes")
		}
	}
	input.OwnershipRevision++
	if got, err := run(scope, actor); err == nil || got != "" || reviews.Load() != 0 {
		t.Fatal("stale ownership reached Kubernetes")
	}
	input.OwnershipRevision--
	if !cloudmanager.ValidCommand([]string{"preflight-workload-scale", scope.Tenant, scope.Project}) {
		t.Fatal("preflight CLI registration missing")
	}
	if _, err := store.ReadWorkloadScalePreview(ctx, actor, scope, input.OwnershipRevision, input.WorkloadScaleInput); err != nil {
		t.Fatalf("read-only account did not produce an authorized preview: %v", err)
	}
	got, err := run(scope, actor)
	var report operations.WorkloadScalePreflightReport
	if err != nil || json.Unmarshal([]byte(got), &report) != nil || !report.Passed || report.Provider != cluster.vendor ||
		report.ClusterVersion == nil || report.ClusterVersion.Version != "1.30.4" ||
		report.ClusterVersion.ObservedAt.IsZero() || report.ClusterVersion.ObservedAt.After(report.CheckedAt) || reviews.Load() != 1 {
		t.Fatalf("unexpected preflight receipt: %+v %v", report, err)
	}
	for _, tc := range []struct {
		reviewMode, kubeMode int32
		check                string
		failure              provider.FailureKind
	}{{1, scaleFixtureReady, "update_authorization", provider.Unauthorized},
		{2, scaleFixtureReady, "update_authorization", provider.InvalidResponse},
		{3, scaleFixtureReady, "update_authorization", provider.InvalidResponse},
		{0, scaleFixtureHPATarget, "live_target", provider.WorkloadManagedByHPA},
		{0, scaleFixtureHPADenied, "live_target", provider.Unauthorized},
		{0, scaleFixtureWrongUID, "live_target", provider.PreconditionFailed}} {
		reviewMode.Store(tc.reviewMode)
		kube.mode.Store(tc.kubeMode)
		got, err := run(scope, actor)
		if err == nil || !strings.Contains(got, `"passed":false`) ||
			!strings.Contains(got, `"failure":"`+string(tc.failure)+`"`) ||
			!strings.Contains(got, `"check":"`+tc.check+`"`) ||
			strings.Contains(got, workloadValue) || strings.Contains(got, scaleFixtureBearer) {
			t.Fatalf("unexpected preflight failure classification: %s %v", got, err)
		}
	}
	kube.mode.Store(scaleFixtureReady)
	reviewMode.Store(4)
	if got, err := run(scope, actor); err == nil || got != "" {
		t.Fatal("credential rotation published a stale preflight result")
	}
	var operationsCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_instance_operations").Scan(&operationsCount); err != nil ||
		operationsCount != 0 || kube.writes.Load() != 0 || kube.replicas.Load() != 0 || reviews.Load() != 5 {
		t.Fatalf("preflight changed state or authorized ineligible targets: %d %d %d %v", operationsCount, kube.writes.Load(), reviews.Load(), err)
	}
}

func writeWorkloadScaleAccessReview(t *testing.T, w http.ResponseWriter, r *http.Request, edit func(map[string]string, map[string]any)) {
	t.Helper()
	var request struct {
		Kind, APIVersion string
		Spec             struct{ ResourceAttributes map[string]string }
	}
	attributes := map[string]string{
		"verb": "update", "group": "apps", "version": "v1", "resource": "deployments", "subresource": "scale",
		"namespace": "allowed", "name": "billing",
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+scaleFixtureBearer ||
		json.NewDecoder(r.Body).Decode(&request) != nil || request.APIVersion != "authorization.k8s.io/v1" ||
		request.Kind != "SelfSubjectAccessReview" || !maps.Equal(request.Spec.ResourceAttributes, attributes) {
		t.Error("invalid authorization review for workload scale")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	status := map[string]any{"allowed": true}
	if edit != nil {
		edit(attributes, status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": request.APIVersion, "kind": request.Kind,
		"spec": map[string]any{"resourceAttributes": attributes}, "status": status})
}
