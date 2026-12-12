package fleet

import (
	"encoding/json"
	"testing"
	"time"
)

func copySample(t *testing.T, source DrillSample) DrillSample {
	t.Helper()
	raw, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	value, err := ReadDrillSample(raw)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestFleetDrillRequiresIdentityContinuity(t *testing.T) {
	p := testPlan()
	at := time.Now()
	up := true
	baseline := DrillSample{PlanSHA: p.digest(), ClusterUID: "cluster-id", Observation: FleetObservation{At: at, APIReady: true, Site: p.Site, APILatencyMS: 50}}
	for _, plant := range p.Nodes {
		node := NodeObservation{Name: plant.Name, Role: plant.Role, UID: "uid-" + plant.Name, Condition: "ready"}
		if plant.Role == "server" {
			node.EtcdReady = &up
		}
		baseline.Observation.Nodes = append(baseline.Observation.Nodes, node)
	}
	during, after := copySample(t, baseline), copySample(t, baseline)
	during.Observation.At = at.Add(10 * time.Second)
	after.Observation.At = at.Add(time.Minute)
	during.Observation.Nodes[0].Condition = "not_ready"
	during.Observation.Nodes[0].EtcdReady = nil
	if _, err := CheckDrill(p, "server-loss", p.Nodes[0].Name, time.Minute, 100, true, baseline, during, after); err != nil {
		t.Fatal(err)
	}
	after.Observation.Nodes[0].UID = "replacement"
	if _, err := CheckDrill(p, "server-loss", p.Nodes[0].Name, time.Minute, 100, true, baseline, during, after); err == nil {
		t.Fatal("unrelated replacement accepted as recovery")
	}
}

func TestFleetDrillCaptureRejectsAmbiguousJSON(t *testing.T) {
	for _, input := range []string{
		`{"cluster_uid":"one","Cluster_UID":"two"}`,
		`{"connector_snapshot":{"sha256":"one","sha256":"two"}}`,
		`{"extra":true}`,
		`{} {}`,
	} {
		if _, err := ReadDrillSample([]byte(input)); err == nil {
			t.Errorf("accepted ambiguous drill capture %s", input)
		}
	}
}
