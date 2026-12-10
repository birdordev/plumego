package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

type proofRemote struct {
	state      string
	breakRead  bool
	breakWrite bool
}

func (r *proofRemote) Run(_ context.Context, _ Node, _ string, args []string, _ io.Reader) ([]byte, error) {
	for i, arg := range args {
		switch arg {
		case "get":
			if args[i+1] == "pvc" {
				return []byte("Bound"), nil
			}
		case "sha256sum":
			return []byte(digest([]byte("site-ready")) + "  /fleet-proof/ready\n"), nil
		case "sh":
			if strings.Contains(args[i+2], "set -C") {
				r.state = args[i+4]
				if r.breakWrite {
					return nil, errors.New("simulated lost response after write")
				}
			} else if r.cleanPath(args[i+5]) && args[i+4] == r.state {
				r.state = ""
			}
			return nil, nil
		case "cat":
			if r.cleanPath(args[i+1]) && !r.breakRead {
				return []byte(r.state), nil
			}
			return nil, errors.New("volume read failed")
		case "rm":
			if r.cleanPath(args[i+2]) {
				r.state = ""
				return nil, nil
			}
		}
	}
	return nil, errors.New("unexpected test command")
}

func (r *proofRemote) cleanPath(path string) bool {
	return r.state != "" && path == "/fleet-proof/accept-"+r.state
}

func TestFleetAcceptancePersistentProbe(t *testing.T) {
	p := testPlan()
	p.Acceptance = &Acceptance{
		Namespace: "proof", Client: "left", Peer: "right", Container: "probe",
		Image:    "registry.example.test/probe@sha256:" + strings.Repeat("c", 64),
		PeerPort: 8080, Service: "backend", ServicePort: 80, Ingress: "route", IngressService: "gateway",
		IngressHost: "proof.example.test", IngressPort: 80, Claim: "proof-claim", ContentSHA: digest([]byte("site-ready")),
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, remote := range []*proofRemote{{}, {breakRead: true}, {breakWrite: true}} {
		shouldFail := remote.breakRead || remote.breakWrite
		s := Station{Plan: p, Remote: remote}
		pod := checkPod{}
		const manifest = `{"spec":{"volumes":[{"name":"proof","persistentVolumeClaim":{"claimName":"proof-claim"}}],
"containers":[{"name":"probe","volumeMounts":[{"name":"proof","mountPath":"/fleet-proof"}]}]}}`
		if err := json.Unmarshal([]byte(manifest), &pod); err != nil {
			t.Fatal(err)
		}
		if err := s.checkPersistentMarker(t.Context(), p.Nodes[0], pod, pod); (err != nil) != shouldFail {
			t.Fatalf("unexpected persistent proof result: %v", err)
		}
		if remote.state != "" {
			t.Fatal("temporary evidence remained on the approved claim")
		}
	}
}

func TestFleetLiveCapacityReadback(t *testing.T) {
	lab := os.Getenv("CMP_FLEET_LAB")
	if lab == "" {
		t.Skip("CMP_FLEET_LAB must reference a disposable k3s server")
	}
	s := Station{Plan: testPlan(), Remote: k3sLabRemote{lab}}
	server := s.Plan.Nodes[0]
	nodes, err := s.clusterNodes(t.Context(), server, false)
	if err != nil {
		t.Fatal(err)
	}
	var valid int
	for _, node := range nodes {
		if node.Ready() && amounts(node.Status.Allocatable).CPUMilli > 0 {
			valid++
		}
	}
	if valid != 3 {
		t.Fatalf("expected three nodes with allocatable capacity, got %d", valid)
	}
	var rv string
	if err := s.readCapacityPods(t.Context(), server, &rv, func(capacityPod) {}); err != nil || rv == "" {
		t.Fatalf("pod snapshot unavailable: %v", err)
	}
}
