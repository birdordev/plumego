package fleet

import (
	"slices"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func healthyDrillObservation(p Plan, at time.Time) FleetObservation {
	o := FleetObservation{Site: p.Site, At: at, APIReady: true, APILatencyMS: 50}
	for _, planned := range p.Nodes {
		n := NodeObservation{Name: planned.Name, Role: planned.Role, UID: "uid-" + planned.Name,
			Condition: "ready", Reachable: true, Service: "active"}
		if n.Role == "server" {
			up := true
			n.EtcdReady = &up
		}
		o.Nodes = append(o.Nodes, n)
	}
	return o
}

func TestFleetDrillCaptureBindsCompleteSnapshot(t *testing.T) {
	station := Station{Plan: testPlan()}
	at := time.Now().UTC()
	o := healthyDrillObservation(station.Plan, at.Add(-time.Second))
	snapshot := localruntime.Snapshot{Connector: localruntime.Connector{
		Registration: localruntime.Registration{ID: "fleet", Agent: "site"},
		Status:       "online", Sequence: 1, LastSeenAt: &at, ObservedAt: &at,
	}, Resources: station.observationResources(o, nil, nil)}
	a, err := station.Plan.drillConnectorSnapshot(snapshot, o.Nodes, at)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(snapshot.Resources)
	b, err := station.Plan.drillConnectorSnapshot(snapshot, o.Nodes, at)
	if err != nil || a != b {
		t.Fatalf("resource order changed evidence: %+v %v", b, err)
	}
	for _, check := range []struct {
		name  string
		alter func([]localruntime.Resource)
	}{
		{"wrong plan", func(r []localruntime.Resource) { r[0].Fleet.PlanSHA256 = digest([]byte("other")) }},
		{"wrong version", func(r []localruntime.Resource) { r[0].Runtime = "v1.33.1+k3s1" }},
		{"other identity", func(r []localruntime.Resource) { r[20].Fleet.NodeUID = "replacement" }},
		{"duplicate resource", func(r []localruntime.Resource) { r[20] = r[9] }},
		{"inconsistent timestamp", func(r []localruntime.Resource) { r[20].Fleet.ObservedAt = at }},
		{"unhealthy host", func(r []localruntime.Resource) { r[20].Fleet.Service = "failed" }},
	} {
		t.Run(check.name, func(t *testing.T) {
			snapshot.Resources = station.observationResources(o, nil, nil)
			check.alter(snapshot.Resources)
			if _, err := station.Plan.drillConnectorSnapshot(snapshot, o.Nodes, at); err == nil {
				t.Fatal("accepted invalid snapshot")
			}
		})
	}
}

func TestFleetDrillConnectorCheckRejectsIncompleteEvidence(t *testing.T) {
	p := testPlan()
	at := time.Now().UTC()
	makeSample := func(start, collected time.Time, status string, seq int64, hash string) DrillSample {
		storedAt := collected.Add(time.Second)
		o := healthyDrillObservation(p, start)
		return DrillSample{PlanSHA: p.digest(), ClusterUID: "cluster-id", Observation: o,
			Connector: &localruntime.Connector{Registration: localruntime.Registration{ID: "fleet", Agent: "site"},
				Status: status, Sequence: seq, ObservedAt: &storedAt, LastSeenAt: &storedAt},
			Snapshot: &DrillConnectorSnapshot{ReadAt: start.Add(time.Second), CollectedAt: collected,
				SHA256: digest([]byte(hash)), RosterSHA: p.drillRosterSHA(o.Nodes)}}
	}
	baseline := makeSample(at, at.Add(-time.Minute), "online", 1, "old")
	during := makeSample(at.Add(time.Minute), baseline.Snapshot.CollectedAt, "offline", 1, "old")
	after := makeSample(at.Add(2*time.Minute), at.Add(90*time.Second), "online", 2, "new")
	for _, check := range []struct {
		name  string
		alter func(*DrillSample, *DrillSample)
	}{
		{"complete", nil},
		{"metadata only", func(down, _ *DrillSample) { down.Snapshot = nil }},
		{"modified offline snapshot", func(down, _ *DrillSample) { down.Snapshot.SHA256 = digest([]byte("other")) }},
		{"unrelated roster", func(_, up *DrillSample) { up.Snapshot.RosterSHA = digest([]byte("other")) }},
		{"heartbeat only", func(_, up *DrillSample) { up.Connector.ObservedAt = baseline.Connector.ObservedAt }},
		{"stale batch", func(down, up *DrillSample) { up.Snapshot.CollectedAt = down.Observation.At }},
		{"future server timestamp", func(_, up *DrillSample) {
			future := up.Snapshot.ReadAt.Add(time.Minute)
			up.Connector.ObservedAt, up.Connector.LastSeenAt = &future, &future
		}},
		{"overlapping capture", func(down, up *DrillSample) { down.Snapshot.ReadAt = up.Observation.At }},
	} {
		t.Run(check.name, func(t *testing.T) {
			down, up := copySample(t, during), copySample(t, after)
			if check.alter != nil {
				check.alter(&down, &up)
			}
			report, err := CheckDrill(p, "connector-loss", "", 2*time.Minute, 100, true, baseline, down, up)
			want := check.alter == nil
			if report.Passed != want || (err == nil) != want {
				t.Fatalf("unexpected check result: %+v %v", report, err)
			}
			if want && (report.RetainedSHA != baseline.Snapshot.SHA256 || report.RecoveredSHA != up.Snapshot.SHA256 || report.ObservedRecoveryMS != 61000) {
				t.Fatalf("incomplete report: %+v", report)
			}
		})
	}
}
