package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

type convergenceFixture struct {
	scale *scaleFixture
	mode  atomic.Int32
}

const (
	convergenceStable int32 = iota
	convergenceTerminating
	convergenceStaleGeneration
	convergenceUnready
	convergenceOldRevision
	convergenceUnavailable
)

func (f *convergenceFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	const path = "/apis/apps/v1/namespaces/allowed/"
	if r.URL.Path != path+"deployments/billing" && r.URL.Path != path+"replicasets" && r.URL.Path != "/api/v1/namespaces/allowed/pods" {
		return false
	}
	if r.Header.Get("Authorization") != "Bearer "+workloadBearer || r.Method != http.MethodGet {
		t.Error("convergence did not use the read-only Kubernetes credential")
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	mode := f.mode.Load()
	switch r.URL.Path {
	case path + "deployments/billing":
		generation := f.scale.writes.Load() + 1
		observed := generation
		if mode == convergenceStaleGeneration {
			observed--
		}
		replicas := f.scale.replicas.Load()
		updated, available := replicas, replicas
		if mode == convergenceOldRevision {
			updated--
		}
		if mode == convergenceUnavailable {
			available--
		}
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]any{"name": "billing", "namespace": "allowed", "uid": "uid-billing", "generation": generation, "resourceVersion": "20"},
			"spec":     map[string]int32{"replicas": replicas},
			"status":   map[string]int32{"observedGeneration": observed, "replicas": replicas, "updatedReplicas": updated, "availableReplicas": available}})
	case path + "replicasets":
		item := convergenceFixtureObject("billing-set", "Deployment", "billing")
		writeConvergenceFixtureList(t, w, r, "apps/v1", "ReplicaSetList", "", []map[string]any{item})
	default:
		items := make([]map[string]any, 0)
		cursor := ""
		if r.URL.Query().Get("continue") == "" {
			cursor = "second/+"
			items = append(items, convergenceFixtureObject("other", "Job", "daily"))
		} else if r.URL.Query().Get("continue") == "second/+" {
			total := f.scale.replicas.Load()
			if mode == convergenceTerminating {
				total = 1
			}
			for i := range total {
				pod := convergenceFixtureObject("billing-"+strconv.Itoa(int(i)), "ReplicaSet", "billing-set")
				if mode == convergenceTerminating {
					pod["metadata"].(map[string]any)["deletionTimestamp"] = "2026-01-01T00:00:00Z"
				}
				ready := "True"
				if mode == convergenceUnready && i == 0 {
					ready = "False"
				}
				pod["status"] = map[string]any{"phase": "Running", "conditions": []map[string]string{{"type": "Ready", "status": ready}}}
				items = append(items, pod)
			}
		} else {
			t.Error("unexpected Pod continuation")
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		writeConvergenceFixtureList(t, w, r, "v1", "PodList", cursor, items)
	}
	return true
}

func convergenceFixtureObject(name, kind, owner string) map[string]any {
	return map[string]any{"metadata": map[string]any{"name": name, "uid": "uid-" + name, "namespace": "allowed",
		"ownerReferences": []map[string]any{{"apiVersion": "apps/v1", "kind": kind, "name": owner, "uid": "uid-" + owner, "controller": true}},
		"annotations":     map[string]string{"fixture": workloadValue}}}
}

func writeConvergenceFixtureList(t *testing.T, w http.ResponseWriter, r *http.Request, version, kind, cursor string, items []map[string]any) {
	t.Helper()
	if r.URL.Query().Get("limit") != "100" {
		t.Error("unbounded convergence list")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": version, "kind": kind, "items": items,
		"metadata": map[string]string{"resourceVersion": "21", "continue": cursor}})
}

func assertWorkloadConvergence(t *testing.T, db *sql.DB, fixture *convergenceFixture, profiles, token, peer, id string,
	wantReplicas, blockedMode, blockedTotal, blockedReady, blockedTerminating int,
) {
	t.Helper()
	store := operations.NewStore(db)
	project := identity.Scope{Tenant: "tenant", Project: "project"}
	if !cloudmanager.ValidCommand([]string{"verify-workload-convergence", project.Tenant, project.Project, id}) {
		t.Fatal("valid convergence command was rejected")
	}
	var output bytes.Buffer
	if err := cloud.RunWorkloadConvergence(t.Context(), store, project, peer, profiles, id, &output); err == nil || output.Len() != 0 {
		t.Fatalf("non-admin token read target Pod state: %v", err)
	}
	verify := func(mode int32, passed bool, pods, ready, terminating int) {
		t.Helper()
		output.Reset()
		fixture.mode.Store(mode)
		err := cloud.RunWorkloadConvergence(t.Context(), store, project, token, profiles, id, &output)
		var report operations.WorkloadConvergenceReport
		if json.Unmarshal(output.Bytes(), &report) != nil || report.Version != operations.WorkloadConvergenceReportVersion ||
			(err == nil) != passed || report.Passed != passed || report.Operation != id ||
			report.ClusterVersion.Version != "1.30.4" || report.Admission.Snapshot == "" || report.Observation == nil ||
			*report.Observation.Desired != wantReplicas || *report.Observation.Pods != pods || *report.Observation.Ready != ready ||
			*report.Observation.Terminating != terminating || strings.Contains(output.String(), workloadValue) {
			t.Fatalf("unexpected workload convergence evidence: %s %v", output.String(), err)
		}
	}
	verify(int32(blockedMode), false, blockedTotal, blockedReady, blockedTerminating)
	verify(convergenceStaleGeneration, false, wantReplicas, wantReplicas, 0)
	if wantReplicas > 0 {
		verify(convergenceOldRevision, false, wantReplicas, wantReplicas, 0)
		verify(convergenceUnavailable, false, wantReplicas, wantReplicas, 0)
	}
	verify(convergenceStable, true, wantReplicas, wantReplicas, 0)
}

func assertSupersededWorkloadConvergence(t *testing.T, db *sql.DB, profiles, token, id string) {
	t.Helper()
	var out bytes.Buffer
	project := identity.Scope{Tenant: "tenant", Project: "project"}
	if err := cloud.RunWorkloadConvergence(t.Context(), operations.NewStore(db), project, token, profiles, id, &out); err == nil || out.Len() != 0 {
		t.Fatalf("newest replica count was accepted as proof of an older scale operation: %v", err)
	}
}
