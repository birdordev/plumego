package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestFleetAPIFailoverRequiresAuditedBackendSwitch(t *testing.T) {
	p := testPlan()
	at := time.Now().UTC()
	samples := [3]DrillSample{}
	backends := []int{0, 1, 2}
	for i, idx := range backends {
		observation := healthyDrillObservation(p, at.Add(time.Duration(i)*time.Minute))
		observation.APILatencyMS = 12000
		if i == 1 {
			observation.Nodes[0].Condition, observation.Nodes[0].EtcdReady = "not_ready", nil
		}
		start := observation.At.Add(time.Second)
		samples[i] = DrillSample{PlanSHA: p.digest(), ClusterUID: "cluster-id", Observation: observation,
			APIProbe: &DrillAPIProbe{Endpoint: p.Endpoint, AuditID: fmt.Sprintf("abcd1234-ab01-412a-9f9f-%012d", i),
				Backend: p.Nodes[idx].Name, BackendUID: observation.Nodes[idx].UID, StartedAt: start,
				FinishedAt: start.Add(40 * time.Millisecond), AuditedAt: start.Add(35 * time.Millisecond)}}
	}
	for _, tc := range []struct {
		name  string
		alter func(*[3]DrillSample)
	}{
		{"proved switch", nil},
		{"health check only", func(s *[3]DrillSample) { s[1].APIProbe = nil }},
		{"old backend was not sampled", func(s *[3]DrillSample) {
			s[0].APIProbe.Backend, s[0].APIProbe.BackendUID = s[1].APIProbe.Backend, s[1].APIProbe.BackendUID
		}},
		{"reused audit ID", func(s *[3]DrillSample) { s[2].APIProbe.AuditID = s[1].APIProbe.AuditID }},
		{"still serving from the failed backend", func(s *[3]DrillSample) {
			s[1].APIProbe.Backend, s[1].APIProbe.BackendUID = s[0].APIProbe.Backend, s[0].APIProbe.BackendUID
		}},
		{"wrong endpoint", func(s *[3]DrillSample) { s[1].APIProbe.Endpoint = "https://direct.example.test:6443" }},
		{"wrong backend UID", func(s *[3]DrillSample) { s[1].APIProbe.BackendUID = "replacement" }},
		{"stale audit", func(s *[3]DrillSample) { s[1].APIProbe.AuditedAt = at }},
		{"slow probe", func(s *[3]DrillSample) { s[2].APIProbe.FinishedAt = s[2].APIProbe.StartedAt.Add(time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := [3]DrillSample{}
			for i, sample := range samples {
				fixture[i] = copySample(t, sample)
			}
			if tc.alter != nil {
				tc.alter(&fixture)
			}
			report, err := CheckDrill(p, "api-failover", p.Nodes[0].Name, 2*time.Minute, 100, true, fixture[0], fixture[1], fixture[2])
			want := tc.alter == nil
			if report.Passed != want || (err == nil) != want {
				t.Fatalf("unexpected result: %+v %v", report, err)
			}
			if want && (report.BaselineBackend != p.Nodes[0].Name || report.FailureBackend != p.Nodes[1].Name ||
				report.RecoveredBackend != p.Nodes[2].Name || report.MaxObservedAPIReadMS != 40 || report.ObservedRecoveryMS != 61040) {
				t.Fatalf("incomplete failover report: %+v", report)
			}
		})
	}
}

func TestFleetAPIProbeRejectsAmbiguousAuditSources(t *testing.T) {
	p := testPlan()
	at := time.Now().UTC()
	observation := healthyDrillObservation(p, at)
	sample := DrillSample{Observation: observation}
	probe := DrillAPIProbe{AuditID: "abcd1234-ab01-412a-9f9f-000000000000", StartedAt: at, FinishedAt: at.Add(time.Second)}
	event := probeAuditEvent{APIVersion: "audit.k8s.io/v1", Kind: "Event", AuditID: probe.AuditID,
		Stage: "ResponseComplete", RequestURI: probeNamespacePath, Verb: "get", ReceivedAt: at, AuditedAt: probe.FinishedAt}
	event.Response.Code = 200
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	event.RequestURI = "/readyz"
	wrongPath, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		audit auditFixture
		pass  bool
	}{
		{"single audited backend", auditFixture{records: map[string][]byte{p.Nodes[1].Name: data}}, true},
		{"multiple audited backends", auditFixture{records: map[string][]byte{p.Nodes[0].Name: data, p.Nodes[1].Name: data}}, false},
		{"different path", auditFixture{records: map[string][]byte{p.Nodes[1].Name: wrongPath}}, false},
		{"incomplete audit visibility", auditFixture{records: map[string][]byte{p.Nodes[1].Name: data}, fail: p.Nodes[2].Name}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			station := Station{Plan: p, Remote: tc.audit}
			result, err := station.bindProbeBackend(t.Context(), sample, probe)
			if (err == nil) != tc.pass || tc.pass && result.Backend != p.Nodes[1].Name {
				t.Fatalf("unexpected audit result: %+v %v", result, err)
			}
		})
	}
	t.Run("unreachable Server does not supply evidence", func(t *testing.T) {
		records := map[string][]byte{p.Nodes[0].Name: data, p.Nodes[1].Name: data}
		station := Station{Plan: p, Remote: auditFixture{records: records}}
		sample.Observation.Nodes[0].Condition = "not_ready"
		got, err := station.bindProbeBackend(t.Context(), sample, probe)
		if err != nil || got.Backend != p.Nodes[1].Name {
			t.Fatalf("expected match on a surviving Server: %+v %v", got, err)
		}
	})
}

type auditFixture struct {
	records map[string][]byte
	fail    string
}

func (f auditFixture) Run(_ context.Context, n Node, script string, args []string, _ io.Reader) ([]byte, error) {
	if n.Name == f.fail || script != drillAPIAuditScript || len(args) != 2 || args[0] != n.SystemID {
		return nil, errors.New("audit fixture read failed")
	}
	return f.records[n.Name], nil
}
