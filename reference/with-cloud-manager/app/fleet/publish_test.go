package fleet

import (
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func TestFleetObservationTimelineDoesNotJoinReplacedNode(t *testing.T) {
	s := Station{Plan: testPlan()}
	now := time.Now().UTC()
	o := FleetObservation{At: now, APIReady: true, Nodes: make([]NodeObservation, len(s.Plan.Nodes))}
	for i := range o.Nodes {
		o.Nodes[i] = NodeObservation{UID: "old-node", Condition: "ready", Reachable: true, Service: "active"}
	}
	first := s.observationResources(o, nil, nil)
	prior, err := s.fleetPrevious(localruntime.Snapshot{Resources: first})
	if err != nil {
		t.Fatal(err)
	}
	o.At = now.Add(time.Minute)
	o.Nodes[0].UID = "new-node"
	o.Nodes[0].Condition = "not_ready"
	o.Nodes[1].Condition = "not_ready"
	next := s.observationResources(o, prior, nil)
	for _, event := range next[1].Fleet.Timeline {
		if !event.At.Equal(o.At) {
			t.Fatal("event from old node was carried to replacement")
		}
	}
	if len(next[2].Fleet.Timeline) != len(first[2].Fleet.Timeline)+1 {
		t.Fatal("matching node lost its state history")
	}
}
