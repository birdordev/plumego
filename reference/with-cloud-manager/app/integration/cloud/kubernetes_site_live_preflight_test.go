package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceLiveKubernetesSitePreflight(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	if !fixture.VerifyWatch {
		t.Skip("live preflight requires the dedicated workload watch permissions")
	}
	db, api := setupBillingSummary(t)
	profile := cloud.KubernetesSiteProfile{Ref: "fixture/preflight-k3s", Site: localKubeSite, CredentialRevision: 2, Config: fixture.Reader}
	file := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, file, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		fmt.Sprintf(`{"id":%q,"provider":"kubernetes-site","credential_ref":%q}`, localKubeAccount, profile.Ref), http.StatusCreated)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", localKubeAccount}, file); err != nil {
		t.Fatal(err)
	}
	profiles := filepath.Join(t.TempDir(), "profiles.json")
	saveWorkloadProfile(t, profiles, map[string]string{profile.Ref: file})
	getenv := func(key string) string {
		if key == cloud.ControllerProfilesEnv {
			return profiles
		}
		return ""
	}
	before := livePreflightInventoryScopes(t, db)
	remote, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	for _, tc := range []struct {
		name, project, mode, token, namespace string
		issue, bindingIssue                   string
	}{
		{name: "list", project: "finance", mode: "list", token: summaryViewer, namespace: liveKubernetesNamespace},
		{name: "watch", project: "finance", mode: "watch", token: summaryViewer, namespace: liveKubernetesNamespace},
		{name: "unauthorized project", project: "shared", mode: "watch", token: summaryAdmin, namespace: liveKubernetesNamespace, bindingIssue: "account_binding_unverified"},
		{name: "Kubernetes rejects ungranted namespace", project: "finance", mode: "list", token: summaryViewer, namespace: "outside-preflight-rbac", issue: "unauthorized"},
		{name: "current rollout binding", project: "finance", mode: "list", token: summaryViewer, namespace: liveKubernetesNamespace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := profile
			selected.Namespaces = []string{tc.namespace}
			if tc.name == "current rollout binding" {
				scheduleResponse(t, api, http.MethodPatch, siteWriteAccountPath, summaryAdmin, `"2"`, `{"action":"enable-write"}`, http.StatusOK)
				selected.CredentialRevision = 3
			}
			saveWorkloadProfile(t, file, selected)
			manifest, err := json.Marshal(map[string]any{"version": 3, "tenant": "tenant", "project": tc.project, "cases": []map[string]any{{
				"name": "dev-preflight", "provider": provider.KubernetesSite, "account": localKubeAccount, "credential_ref": profile.Ref,
				"region": profile.Site, "expected_identity": remote, "kind": provider.KubernetesCluster, "minimum_objects": 1, "max_requests": 40,
				"kubernetes": map[string]any{"git_version": fixture.GitVersion, "workload_probe": tc.mode,
					"namespaces": []string{tc.namespace}, "minimum_workloads": 1},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			err = commands.RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), identity.Scope{Tenant: "tenant", Project: tc.project},
				tc.token, getenv, bytes.NewReader(manifest), &output, nil)
			var report struct {
				Passed       bool   `json:"passed"`
				BindingIssue string `json:"binding_issue"`
				Cases        []struct {
					Issue      string `json:"issue"`
					Revision   int64  `json:"profile_credential_revision"`
					Kubernetes struct {
						Version   string `json:"git_version"`
						Mode      string `json:"workload_probe"`
						Workloads int    `json:"workloads"`
					} `json:"kubernetes"`
				} `json:"cases"`
			}
			passed := tc.issue == "" && tc.bindingIssue == ""
			if json.Unmarshal(output.Bytes(), &report) != nil || (err == nil) != passed || report.Passed != passed || report.BindingIssue != tc.bindingIssue {
				t.Fatalf("real Kubernetes preflight = %s (%v)", output.String(), err)
			}
			if tc.bindingIssue != "" {
				if len(report.Cases) != 0 {
					t.Fatal("unauthorized project reached a live probe")
				}
				return
			}
			if len(report.Cases) != 1 || report.Cases[0].Issue != tc.issue {
				t.Fatalf("unexpected live Kubernetes case = %+v", report.Cases)
			}
			observed := report.Cases[0]
			if passed && (observed.Revision != selected.CredentialRevision || observed.Kubernetes.Version != fixture.GitVersion ||
				observed.Kubernetes.Mode != tc.mode || observed.Kubernetes.Workloads < 1) {
				t.Fatalf("live preflight omitted the observed version or workloads: %+v", observed)
			}
			if tc.name == "current rollout binding" {
				fingerprint := identity.CloudAccountBinding{Provider: provider.KubernetesSite, RemoteIdentity: remote, CredentialRef: profile.Ref}.Fingerprint()
				snapshot, err := operations.NewStore(db).ProjectRollout(t.Context(), summaryViewer, identity.Scope{Tenant: "tenant", Project: "finance"})
				if err != nil || !slices.ContainsFunc(snapshot.Accounts, func(a operations.AccountRollout) bool {
					return a.Account == localKubeAccount && a.CredentialRevision == observed.Revision && a.BindingFingerprint == fingerprint
				}) {
					t.Fatalf("preflight evidence did not match the live rollout bindings: %v", err)
				}
			}
		})
	}
	if livePreflightInventoryScopes(t, db) != before {
		t.Fatal("preflight changed the persisted inventory")
	}
}

func livePreflightInventoryScopes(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_inventory_scopes WHERE tenant_id='tenant' AND account_id=$1`, localKubeAccount).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
