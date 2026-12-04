package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceClusterWatchIsolation(t *testing.T) {
	const root = "/v1/tenants/lab/projects/compute/assets/kubernetes-clusters/"
	build := strings.Repeat("a", 40)
	fault := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	faultEnd, deadline := fault.Add(time.Minute), fault.Add(2*time.Minute)
	healthyClaim, affectedClaim, recoveryClaim := fault.Add(time.Second), fault.Add(2*time.Second), faultEnd.Add(time.Second)
	for _, tc := range []struct {
		name, issue, fatal string
		site               bool
	}{
		{name: "proves both clusters in approved windows"},
		{name: "proves separate accounts and versions for self-managed sites", site: true},
		{name: "self-managed healthy evidence claims affected account", site: true, fatal: "outside the approved account scope"},
		{name: "self-managed healthy round reports affected version", site: true, fatal: "parent cluster version was not verified"},
		{name: "self-managed healthy live version changed", site: true, issue: "healthy_cluster_version_unverified"},
		{name: "self-managed same account", site: true, fatal: "invalid Kubernetes watch isolation manifest"},
		{name: "self-managed same anchor in another region", site: true, fatal: "invalid Kubernetes watch isolation manifest"},
		{name: "self-managed controller build missing", site: true, fatal: "invalid Kubernetes watch isolation manifest"},
		{name: "self-managed healthy version missing", site: true, fatal: "invalid Kubernetes watch isolation manifest"},
		{name: "self-managed version observation bound missing", site: true, fatal: "invalid Kubernetes watch isolation manifest"},
		{name: "public cloud declares a separate healthy account", fatal: "invalid Kubernetes watch isolation manifest"},
		{name: "new live snapshot has the recovered identities"},
		{name: "healthy commit crosses boundary", issue: "healthy_successful_rounds_below_minimum"},
		{name: "missing attempt during fault", issue: "affected_fault_window_claim_missing"},
		{name: "attempt with no verified failure", issue: "affected_fault_window_failure_missing"},
		{name: "recovery commit at deadline", issue: "affected_recovery_round_missing"},
		{name: "wrong workload set was published before deadline", issue: "affected_recovery_snapshot_unverified"},
		{name: "legacy round lacks snapshot evidence", issue: "affected_recovery_snapshot_unverified"},
		{name: "incomplete snapshot evidence", fatal: "invalid workload watch snapshot evidence"},
		{name: "recovery snapshot was observed before the approved minimum", issue: "affected_recovery_snapshot_unverified"},
		{name: "healthy p95 too high", issue: "healthy_p95_above_maximum"},
		{name: "recovery snapshot too old", issue: "snapshot_before_minimum"},
		{name: "past watch flipped to another deployment", fatal: "API build revision was not verified"},
		{name: "healthy plan substituted", fatal: "healthy watch plan does not match"},
		{name: "other account supplying evidence", fatal: "outside the approved account scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			healthyCommit, recoveryCommit := healthyClaim.Add(time.Second), recoveryClaim.Add(time.Second)
			healthyWait := 5 * time.Millisecond
			const affectedAccount = "cloud-account"
			const healthySiteAccount = "healthy-site-account"
			const affectedVersion = "v1.34.12+k3s1"
			const healthyVersion = "v1.35.4+k3s1"
			account, providerName := affectedAccount, provider.TencentCVM
			if tc.site {
				account, providerName = healthySiteAccount, provider.KubernetesSite
			}
			archivedSnapshot := "c2e86da8-3105-437c-bfd9-3aca61388a1e"
			switch tc.name {
			case "healthy commit crosses boundary":
				healthyCommit = faultEnd
			case "recovery commit at deadline":
				recoveryCommit = deadline
			case "healthy p95 too high":
				healthyWait = 50 * time.Millisecond
			case "other account supplying evidence":
				account = "foreign-account"
			case "self-managed healthy evidence claims affected account":
				account = affectedAccount
			case "new live snapshot has the recovered identities":
				archivedSnapshot = "9d7c38d0-3f09-4cc5-bdc1-af336b934e63"
			}
			var log bytes.Buffer
			record := func(schedule, fence int, message, account string, stamps map[string]any) {
				t.Helper()
				stamps["msg"], stamps["schema_version"], stamps["tenant"] = message, 1, "lab"
				stamps["schedule_id"], stamps["fence"], stamps["account"], stamps["provider"] = schedule, fence, account, providerName
				if tc.site {
					stamps["controller_revision"] = build
				}
				if err := json.NewEncoder(&log).Encode(stamps); err != nil {
					t.Fatal(err)
				}
			}
			claim := func(schedule, fence int, account string, claimed time.Time, wait time.Duration) {
				record(schedule, fence, controller.WorkloadWatchDispatchEvent, account, map[string]any{
					"kind": controller.WorkloadWatchScheduleKind, "claimed_at": claimed, "due_at": claimed.Add(-wait), "due_wait_ms": wait.Milliseconds(),
				})
			}
			round := func(schedule, fence int, account string, claimed, commit time.Time) {
				fields := map[string]any{
					"finished_at": claimed.Add(time.Millisecond), "committed_by": commit,
				}
				if tc.site {
					version := affectedVersion
					if schedule == 7 && tc.name != "self-managed healthy round reports affected version" {
						version = healthyVersion
					}
					fields["cluster_version"] = inventory.ClusterVersionObservation{Version: version, ObservedAt: fault}
				}
				if tc.name != "legacy round lacks snapshot evidence" {
					fields["snapshot_id"] = archivedSnapshot
					fields["snapshot_observed_at"] = claimed
					if tc.name == "recovery snapshot was observed before the approved minimum" {
						fields["snapshot_observed_at"] = fault.Add(-time.Second)
					}
					digest := releaseSHA256([]byte("approved\nDeployment\nprivate-workload\nfixture-uid\n"))
					if tc.name == "wrong workload set was published before deadline" {
						digest = releaseSHA256([]byte("approved\nDeployment\nprivate-workload\nold-uid\n"))
					}
					fields["workload_identities_sha256"] = digest
					if tc.name == "incomplete snapshot evidence" {
						delete(fields, "snapshot_observed_at")
					}
				}
				record(schedule, fence, controller.WorkloadWatchRoundEvent, account, fields)
			}
			round(7, 1, account, healthyClaim, healthyCommit)
			claim(7, 1, account, healthyClaim, healthyWait)
			round(7, 1, account, healthyClaim, healthyCommit)
			if tc.name != "missing attempt during fault" {
				claim(9, 1, affectedAccount, affectedClaim, 0)
			}
			if tc.name != "attempt with no verified failure" && tc.name != "missing attempt during fault" {
				record(9, 1, controller.WorkloadWatchRoundFailedEvent, affectedAccount, map[string]any{
					"outcome": "failure", "finished_at": affectedClaim.Add(time.Millisecond),
					"committed_by": affectedClaim.Add(time.Second),
				})
			}
			claim(9, 2, affectedAccount, recoveryClaim, 0)
			round(9, 2, affectedAccount, recoveryClaim, recoveryCommit)
			path := filepath.Join(t.TempDir(), "watch.ndjson")
			if err := os.WriteFile(path, log.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			maxWait := int64(20)
			policy := watchIsolationPolicy{
				watchIsolationCoordinates: watchIsolationCoordinates{
					Tenant: "lab", Project: "compute", Account: affectedAccount, Provider: providerName, APIRevision: build,
					FaultStartedAt: fault, FaultEndedAt: faultEnd, RecoveryDeadline: deadline,
					Healthy:  watchIsolationSite{Region: "region-west", Cluster: "healthy-cluster", ScheduleID: "7"},
					Affected: watchIsolationSite{Region: "region-east", Cluster: "affected-cluster", ScheduleID: "9"},
				},
				Version: 1, HealthyMinRounds: 1, HealthyMaxWait: &maxWait, ObservedSince: fault,
				Expected: []workloadIdentity{{Namespace: "approved", Kind: "Deployment", Name: "private-workload", UID: "fixture-uid"}},
			}
			if tc.site {
				policy.HealthyAccount, policy.ControllerRevision = healthySiteAccount, build
				policy.KubernetesVersion, policy.HealthyKubernetesVersion = affectedVersion, healthyVersion
				policy.ClusterVersionObservedSince = &fault
			}
			switch tc.name {
			case "recovery snapshot too old":
				policy.ObservedSince = recoveryClaim
			case "self-managed same account":
				policy.HealthyAccount = affectedAccount
			case "self-managed same anchor in another region":
				policy.Healthy.Cluster = policy.Affected.Cluster
			case "self-managed controller build missing":
				policy.ControllerRevision = ""
			case "self-managed healthy version missing":
				policy.HealthyKubernetesVersion = ""
			case "self-managed version observation bound missing":
				policy.ClusterVersionObservedSince = nil
			case "public cloud declares a separate healthy account":
				policy.HealthyAccount = healthySiteAccount
			}
			snapshot := inventory.ClusterSnapshotInfo{Snapshot: "c2e86da8-3105-437c-bfd9-3aca61388a1e", ObservedAt: faultEnd, Total: 1}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				params := r.URL.Query()
				if tc.fatal != "" && tc.fatal != "API build revision was not verified" && tc.fatal != "healthy watch plan does not match" {
					t.Error("invalid manifest or log reached the project API")
				}
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer project-reader" {
					t.Error("request escaped the approved scope")
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set(models.BuildRevisionHeader, build)
				status := inventory.ClusterWorkloadStatus{State: "observing", AsOf: deadline,
					Snapshot: &inventory.ClusterWorkloadStatusSnapshot{
						ID: snapshot.Snapshot, Total: snapshot.Total, ObservedAt: snapshot.ObservedAt, WatchRoundStartedAt: &recoveryClaim,
					}, Watch: &inventory.ClusterWorkloadStatusPlan{Enabled: true, Provider: providerName}}
				var data any
				site := policy.Affected
				wantAccount := affectedAccount
				if tc.site {
					status.ClusterVersion = &inventory.ClusterVersionObservation{Version: affectedVersion, ObservedAt: fault}
				}
				switch r.URL.Path {
				case root + site.Cluster + "/workloads":
					data = inventory.ClusterWorkloadsPage{ClusterSnapshotInfo: snapshot, Workloads: []provider.ClusterWorkload{
						{Namespace: "approved", Kind: "Deployment", Name: "private-workload", UID: "fixture-uid"},
					}}
				case root + site.Cluster + "/workloads/status":
					if tc.name == "past watch flipped to another deployment" {
						w.Header().Set(models.BuildRevisionHeader, strings.Repeat("b", 40))
					}
					status.Watch.ScheduleID = site.ScheduleID
					data = status
				case root + policy.Healthy.Cluster + "/workloads/status":
					site = policy.Healthy
					status.Watch.ScheduleID = site.ScheduleID
					if tc.site {
						wantAccount = healthySiteAccount
						status.ClusterVersion.Version = healthyVersion
						if tc.name == "self-managed healthy live version changed" {
							status.ClusterVersion.Version = affectedVersion
						}
					}
					if tc.name == "healthy plan substituted" {
						status.Watch.ScheduleID = "8"
					}
					data = status
				default:
					t.Errorf("unexpected API path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if params.Get("region") != site.Region || params.Get("account") != wantAccount {
					t.Error("request changed the approved account or region")
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(server.Close)
			raw, err := json.Marshal(policy)
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw, '\n')
			var out bytes.Buffer
			err = RunGovernanceClient(t.Context(), []string{"verify-cluster-watch-isolation", "lab", "compute", "--dispatch-log", path},
				server.URL, "project-reader", bytes.NewReader(raw), &out, nil)
			if tc.fatal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fatal) || out.Len() != 0 {
					t.Fatalf("invalid evidence produced output %q %v", out.String(), err)
				}
				return
			}
			passed := tc.issue == ""
			var report watchIsolationReport
			if parseErr := json.Unmarshal(out.Bytes(), &report); parseErr != nil || (err == nil) != passed ||
				report.ThresholdMet != passed || report.DispatchLogSHA256 != releaseSHA256(log.Bytes()) ||
				report.ManifestSHA256 != releaseSHA256(raw) || report.AffectedSnapshot != snapshot.Snapshot ||
				strings.Contains(out.String(), "private-workload") || (!passed && !slices.Equal(report.Issues, []string{tc.issue})) {
				t.Fatalf("unexpected isolation report: %s %v %v", out.String(), err, parseErr)
			}
			if passed && (report.HealthyWait.Claims != 1 || report.HealthyWait.P95 != 5 ||
				report.HealthySuccessfulRounds != 1 || report.AffectedClaims != 1 ||
				report.AffectedFailedRounds != 1 || report.RecoveryRounds != 1 ||
				report.RecoveredSnapshot == nil || report.RecoveredSnapshot.ID != archivedSnapshot ||
				!report.RecoveredSnapshot.CommittedBy.Equal(recoveryCommit)) {
				t.Fatalf("incorrect cohort results: %+v", report)
			}
		})
	}
}
