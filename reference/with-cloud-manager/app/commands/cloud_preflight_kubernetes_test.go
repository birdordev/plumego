package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const kubernetesPreflightFixtureVersion = "v1.34.12+k3s1"
const kubernetesPreflightFixtureToken = "fixture-private-site-reader"

func TestAcceptanceProjectKubernetesSitePreflight(t *testing.T) {
	for _, tc := range []struct {
		name, issue, bindingIssue string
		requests                  int32
	}{
		{name: "list", requests: 13},
		{name: "watch", requests: 18},
		{name: "wrong namespaces", issue: "profile_scope_mismatch"},
		{name: "stale profile", issue: "profile_revision_mismatch"},
		{name: "wrong version", issue: "cluster_version_mismatch", requests: 3},
		{name: "version drift", issue: "cluster_version_mismatch", requests: 13},
		{name: "watch forbidden", issue: "unauthorized", requests: -1},
		{name: "minimum workload count", issue: "minimum_workloads_not_met", requests: 13},
		{name: "request budget", issue: "request_budget_exhausted", requests: 4},
		{name: "not shared", bindingIssue: "account_binding_unverified"},
		{name: "grant revoked", bindingIssue: "account_binding_changed", requests: 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry, getenv, requests := kubernetesPreflightFixture(t, tc.name)
			scope := identity.Scope{Tenant: "lab", Project: "compute"}
			reads := 0
			binding := &cloudPreflightBindingSource{scope: scope, read: func(_ context.Context, accounts []string) (identity.CloudAccountBindingSnapshot, error) {
				reads++
				if len(accounts) != 1 || accounts[0] != entry.Account {
					t.Fatal("preflight queried an unapproved account")
				}
				if tc.name == "not shared" || (tc.name == "grant revoked" && reads == 2) {
					return identity.CloudAccountBindingSnapshot{}, identity.ErrForbidden
				}
				return identity.CloudAccountBindingSnapshot{AsOf: time.Now(), Accounts: map[string]identity.CloudAccountBinding{
					entry.Account: {Provider: entry.Provider, Mode: "read_only", Revision: 2, CredentialRef: entry.CredentialRef, RemoteIdentity: entry.ExpectedIdentity},
				}}, nil
			}}
			input := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: scope.Tenant, Project: scope.Project, Cases: []cloudPreflightCase{entry}})
			var out bytes.Buffer
			err := runCloudPreflight(t.Context(), getenv, bytes.NewReader(input), &out, nil, binding)
			var report cloudPreflightReport
			passed := tc.issue == "" && tc.bindingIssue == ""
			if json.Unmarshal(out.Bytes(), &report) != nil || report.Passed != passed || (err == nil) != passed || report.BindingIssue != tc.bindingIssue ||
				(report.Binding != nil) != passed || (tc.requests >= 0 && requests.Load() != tc.requests) {
				t.Fatalf("preflight = %+v, requests = %d, error = %v", report, requests.Load(), err)
			}
			if tc.name == "not shared" {
				if len(report.Cases) != 0 || reads != 1 {
					t.Fatal("authorization failure reached the cluster")
				}
				return
			}
			if len(report.Cases) != 1 || report.Cases[0].Issue != tc.issue {
				t.Fatalf("incorrect case result: %+v", report.Cases)
			}
			attempts := report.Cases[0].Requests
			if attempts < int(requests.Load()) || attempts > entry.MaxRequests || (tc.requests >= 0 && attempts != int(tc.requests)) {
				t.Fatalf("incorrect attempt count: budgeted %d, received %d", attempts, requests.Load())
			}
			if passed && (!cloudPreflightCaseVerified(entry, report.Cases[0]) || report.Cases[0].ProfileRevision != 2) {
				t.Fatalf("successful case is not verifiable: %+v", report.Cases[0])
			}
			for _, secret := range []string{kubernetesPreflightFixtureToken, entry.CredentialRef, entry.ExpectedIdentity, "approved-dev", "resourceVersion"} {
				if strings.Contains(out.String(), secret) {
					t.Fatal("report disclosed private cluster metadata")
				}
			}
		})
	}
}

func kubernetesPreflightFixture(t *testing.T, scenario string) (cloudPreflightCase, func(string) string, *atomic.Int32) {
	t.Helper()
	var requests, versions atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+kubernetesPreflightFixtureToken {
			t.Error("preflight used an unexpected method or credential")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body string
		switch r.URL.Path {
		case "/api/v1/namespaces/anchor":
			body = `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"anchor","uid":"fixture-anchor"}}`
		case "/version":
			count := versions.Add(1)
			version := kubernetesPreflightFixtureVersion
			if scenario == "version drift" && count > 1 {
				version = "v1.35.1+k3s1"
			}
			body = fmt.Sprintf(`{"gitVersion":%q}`, version)
		default:
			name := path.Base(r.URL.Path)
			kind := map[string]string{"deployments": "Deployment", "statefulsets": "StatefulSet", "daemonsets": "DaemonSet", "jobs": "Job", "cronjobs": "CronJob"}[name]
			version := "apps/v1"
			if name == "jobs" || name == "cronjobs" {
				version = "batch/v1"
			}
			if kind == "" || r.URL.Path != "/apis/"+version+"/namespaces/approved-dev/"+name {
				t.Error("preflight escaped the approved namespace")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.URL.Query().Get("watch") == "true" {
				if scenario == "watch forbidden" && name == "jobs" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if r.URL.Query().Get("resourceVersion") != "7" {
					t.Error("watch did not use the version from the list")
				}
				body = `{"type":"BOOKMARK","object":{"metadata":{"resourceVersion":"8"}}}`
			} else {
				body = fmt.Sprintf(`{"kind":%q,"apiVersion":%q,"metadata":{"resourceVersion":"7"},"items":[]}`, kind+"List", version)
			}
		}
		if _, err := fmt.Fprint(w, body); err != nil && r.Context().Err() == nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	profile := cloud.KubernetesSiteProfile{Ref: "fixture/k3s", CredentialRevision: 2, Site: "lab-k3s", Config: kubernetes.Config{
		Endpoint: server.URL, CA: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), Token: kubernetesPreflightFixtureToken,
		IdentityNamespace: "anchor", IdentityUID: "fixture-anchor", Namespaces: []string{"approved-dev"}, EndpointNetworks: []string{"127.0.0.1/32", "::1/128"},
	}}
	remote, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	entry := cloudPreflightCase{Name: "lab-site", Provider: provider.KubernetesSite, Account: "k3s-lab", CredentialRef: profile.Ref, ExpectedIdentity: remote,
		Region: profile.Site, Kind: provider.KubernetesCluster, MaxRequests: 32, MinimumObjects: new(1),
		Kubernetes: &kubernetesSitePreflightSpec{GitVersion: kubernetesPreflightFixtureVersion, Namespaces: []string{"approved-dev"},
			WorkloadProbe: preflightKubernetesList, MinimumWorkloads: new(0)}}
	switch scenario {
	case "watch", "watch forbidden":
		entry.Kubernetes.WorkloadProbe = preflightKubernetesWatch
	case "wrong namespaces":
		entry.Kubernetes.Namespaces = []string{"another-project"}
	case "stale profile":
		profile.CredentialRevision--
	case "wrong version":
		entry.Kubernetes.GitVersion = "v1.35.1+k3s1"
	case "minimum workload count":
		*entry.Kubernetes.MinimumWorkloads = 1
	case "request budget":
		entry.MaxRequests = 4
	}
	file := filepath.Join(t.TempDir(), "site.json")
	if err := os.WriteFile(file, marshalReleasePreflightFixture(t, profile), 0600); err != nil {
		t.Fatal(err)
	}
	return entry, preflightControllerProfiles(t, map[string]string{profile.Ref: file}), &requests
}
