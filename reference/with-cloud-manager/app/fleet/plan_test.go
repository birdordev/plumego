package fleet

import (
	"fmt"
	"strings"
	"testing"
)

func testPlan() Plan {
	p := Plan{
		ID: "lab", Tenant: "tenant", Project: "project", Site: "room-a",
		Endpoint: "https://k3s.example.test:6443", PodCIDR: "10.42.0.0/16", ServiceCIDR: "10.43.0.0/16",
		Version: "v1.34.11+k3s1", BinarySHA256: strings.Repeat("a", 64), OSID: "ubuntu", OSVersion: "24.04", SSHUser: "operator",
	}
	for i := 1; i <= 20; i++ {
		role := "agent"
		if i <= 3 {
			role = "server"
		}
		p.Nodes = append(p.Nodes, Node{
			Name: fmt.Sprintf("node-%02d", i), Role: role, Address: fmt.Sprintf("192.168.1.%d", i+20),
			SystemID: fmt.Sprintf("abcd1234-ab01-412a-9f9f-%012d", i), Account: "rack", OwnershipRevision: 3,
		})
	}
	return p
}

func TestFleetPlan(t *testing.T) {
	p := testPlan()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	nodes, err := p.Select([]string{"node-05", "node-01"}, 4)
	if err != nil || nodes[0].Name != "node-01" {
		t.Fatalf("unexpected fleet selection: %v %v", nodes, err)
	}
	if _, err := p.Select([]string{"node-01", "node-01"}, 4); err == nil {
		t.Fatal("duplicate selection accepted")
	}
	cases := map[string]func(*Plan){
		"duplicate address":  func(p *Plan) { p.Nodes[5].Address = p.Nodes[1].Address },
		"duplicate system":   func(p *Plan) { p.Nodes[5].SystemID = p.Nodes[1].SystemID },
		"invalid role order": func(p *Plan) { p.Nodes[1].Role = "agent" },
		"CIDR overlap":       func(p *Plan) { p.ServiceCIDR = p.PodCIDR },
		"vip overlap":        func(p *Plan) { p.Endpoint = "https://10.42.1.1:6443" },
		"unapproved local disk": func(p *Plan) {
			p.Nodes[0].PXE = &PXE{
				MAC: "02:00:00:00:00:01", Disk: "/dev/sda", ImageSHA256: strings.Repeat("b", 64), Installer: "installer",
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p := testPlan()
			mutate(&p)
			if err := p.Validate(); err == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
}
