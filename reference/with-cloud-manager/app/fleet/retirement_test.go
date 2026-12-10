package fleet

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestFleetLiveConditionalNodeRetirement(t *testing.T) {
	lab := os.Getenv("CMP_FLEET_LAB")
	if lab == "" {
		t.Skip("CMP_FLEET_LAB must reference a disposable k3s server")
	}
	s := Station{Plan: testPlan(), Remote: k3sLabRemote{lab}}
	server := s.Plan.Nodes[0]
	const name = "fleet-retirement-witness"
	dry := `{"apiVersion":"v1","kind":"Node","metadata":{"name":"` + name + `","labels":{"cloud-manager.birdordev.com/fleet-proof":"retirement"}},"spec":{"unschedulable":true}}`
	raw, err := s.Kubernetes(t.Context(), server, strings.NewReader(dry), "create", "-f", "-", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var node ClusterNode
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	if err := s.deleteNode(t.Context(), server, name, "wrong-node-uid", node.Metadata.ResourceVersion); err == nil {
		t.Fatal("Kubernetes accepted a stale retirement")
	}
	nodes, err := s.clusterNodes(t.Context(), server, false)
	if err != nil || nodes[name].Metadata.UID != node.Metadata.UID {
		t.Fatalf("old node changed after stale request: %v", err)
	}
	if err := s.deleteNode(t.Context(), server, name, node.Metadata.UID, nodes[name].Metadata.ResourceVersion); err != nil {
		t.Fatal(err)
	}
	nodes, err = s.clusterNodes(t.Context(), server, false)
	if _, exists := nodes[name]; err != nil || exists {
		t.Fatalf("old node still present: %v", err)
	}
}
