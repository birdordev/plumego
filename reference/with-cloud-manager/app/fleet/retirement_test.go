package fleet

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestFleetLiveConditionalNodeRetirement(t *testing.T) {
	lab := os.Getenv("CMP_FLEET_LAB")
	if lab == "" {
		t.Skip("CMP_FLEET_LAB must reference a disposable k3s server")
	}
	s := Station{Plan: testPlan(), Remote: k3sLabRemote{lab}}
	server := s.Plan.Nodes[0]
	name := "fleet-retire-" + strings.ToLower(rand.Text())
	dry := `{"apiVersion":"v1","kind":"Node","metadata":{"name":"` + name + `","labels":{"cloud-manager.birdordev.com/fleet-proof":"retirement"}},"spec":{"unschedulable":true}}`
	raw, err := s.Kubernetes(t.Context(), server, strings.NewReader(dry), "create", "-f", "-", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var node ClusterNode
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := s.Kubernetes(ctx, server, nil, "delete", "node", name, "--ignore-not-found", "--wait=false"); err != nil {
			t.Error(err)
		}
	})
	if err := s.deleteNode(t.Context(), server, name, "wrong-node-uid", node.Metadata.ResourceVersion); err == nil {
		t.Fatal("Kubernetes accepted a stale retirement")
	}
	nodes, err := s.clusterNodes(t.Context(), server, false)
	if err != nil || nodes[name].Metadata.UID != node.Metadata.UID {
		t.Fatalf("old node changed after stale request: %v", err)
	}
	for range 5 {
		current, exists := nodes[name]
		if !exists {
			return
		}
		if current.Metadata.UID != node.Metadata.UID {
			t.Fatal("test node identity changed")
		}
		_ = s.deleteNode(t.Context(), server, name, node.Metadata.UID, current.Metadata.ResourceVersion)
		nodes, err = s.clusterNodes(t.Context(), server, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, exists := nodes[name]; exists {
		t.Fatal("old node still present after conditional removal")
	}
}
