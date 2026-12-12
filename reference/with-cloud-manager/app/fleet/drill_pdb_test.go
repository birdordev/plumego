package fleet

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestFleetPDBDrillRequiresBlockedAndRecoveredGenerations(t *testing.T) {
	p := testPlan()
	p.PDBDrill = &PDBDrill{Namespace: "probe", Pod: "pod", Budget: "budget"}
	at := time.Now().UTC()
	var samples [3]DrillSample
	for i := range samples {
		observation := healthyDrillObservation(p, at.Add(time.Duration(i)*time.Minute))
		start := observation.At.Add(time.Second)
		samples[i] = DrillSample{PlanSHA: p.digest(), ClusterUID: "cluster-id", Observation: observation,
			PDBProbe: &DrillPDBProbe{Target: *p.PDBDrill, PodUID: "pod-uid", BudgetUID: "budget-uid",
				Node: p.Nodes[0].Name, NodeUID: observation.Nodes[0].UID, Generation: int64(i + 1),
				DisruptionsAllowed: 1, HTTPStatus: http.StatusCreated, StartedAt: start, FinishedAt: start.Add(time.Second)}}
	}
	blocked := samples[1].PDBProbe
	blocked.DisruptionsAllowed, blocked.HTTPStatus, blocked.Cause = 0, http.StatusTooManyRequests, pdbRejectionCause
	for _, tc := range []struct {
		name  string
		alter func(*[3]DrillSample)
	}{
		{"complete", nil},
		{"http rate limit", func(s *[3]DrillSample) { s[1].PDBProbe.Cause = "" }},
		{"changed pod", func(s *[3]DrillSample) { s[2].PDBProbe.PodUID = "replacement" }},
		{"recreated budget", func(s *[3]DrillSample) { s[2].PDBProbe.BudgetUID = "replacement" }},
		{"unchanged generation", func(s *[3]DrillSample) { s[2].PDBProbe.Generation = s[1].PDBProbe.Generation }},
		{"changed target", func(s *[3]DrillSample) { s[2].PDBProbe.Target.Namespace = "another" }},
		{"stale window", func(s *[3]DrillSample) { s[1].PDBProbe.StartedAt = at }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fixture [3]DrillSample
			for i, sample := range samples {
				fixture[i] = copySample(t, sample)
			}
			if tc.alter != nil {
				tc.alter(&fixture)
			}
			result, err := CheckDrill(p, "pdb-block", p.Nodes[0].Name, 2*time.Minute, 100, true, fixture[0], fixture[1], fixture[2])
			want := tc.alter == nil
			if result.Passed != want || (err == nil) != want {
				t.Fatalf("unexpected PDB result: %+v %v", result, err)
			}
			if want && (result.PDB == nil || result.PDB.Generations != [3]int64{1, 2, 3} || result.ObservedRecoveryMS != 62000) {
				t.Fatalf("incomplete PDB report: %+v", result)
			}
		})
	}
}

func TestFleetPDBProbeSendsOnlyUIDBoundDryRunAndRejectsRateLimit(t *testing.T) {
	const path = "/api/v1/namespaces/probe/pods/pod/eviction"
	for _, expectPDB := range []bool{true, false} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != path || r.URL.RawQuery != "dryRun=All" ||
				r.Header.Get("Authorization") != "Bearer fixture-only" {
				t.Error("unexpected PDB dry-run request")
			}
			var request struct {
				Version       string `json:"apiVersion"`
				Kind          string `json:"kind"`
				Metadata      struct{ Name, Namespace string }
				DeleteOptions struct {
					DryRun        []string
					Preconditions struct{ UID, ResourceVersion string }
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			options := request.DeleteOptions
			if request.Version != "policy/v1" || request.Kind != "Eviction" || request.Metadata.Name != "pod" ||
				request.Metadata.Namespace != "probe" || len(options.DryRun) != 1 || options.DryRun[0] != "All" ||
				options.Preconditions.UID != "pod-uid" || options.Preconditions.ResourceVersion != "42" {
				t.Error("request did not pin the dry-run target and resource version")
			}
			result := map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Failure", "reason": "TooManyRequests", "code": 429}
			if expectPDB {
				result["details"] = map[string]any{"causes": []map[string]string{{"reason": pdbRejectionCause}}}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			if err := json.NewEncoder(w).Encode(result); err != nil {
				t.Error(err)
			}
		}))
		endpoint, err := url.Parse(server.URL + path)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		prober := pdbProbeClient{client: server.Client(), token: "fixture-only"}
		code, cause, err := prober.dryRunEviction(t.Context(), endpoint, PDBDrill{Namespace: "probe", Pod: "pod"},
			pdbProbeState{pod: "pod-uid", podVersion: "42"})
		server.Close()
		if code != 429 || (err == nil) != expectPDB || (cause == pdbRejectionCause) != expectPDB {
			t.Fatalf("unexpected rejection: HTTP %d cause=%q err=%v", code, cause, err)
		}
	}
}
