package fleet

import (
	"strings"
	"testing"
	"time"
)

func TestFleetNetworkPlanAndRegistration(t *testing.T) {
	plan := testPlan()
	plan.Endpoint = "https://192.168.1.100:6443"
	plan.Network = &NetworkPlan{
		ManagementCIDR:   "192.168.1.0/24",
		BMCCIDR:          "192.168.2.0/24",
		PXECIDR:          "192.168.3.0/24",
		RegistrationIPv4: []string{"192.168.1.100"},
	}
	result, err := CheckNetwork(t.Context(), plan)
	if err != nil || len(result.Resolved) != 1 || result.Resolved[0] != "192.168.1.100" {
		t.Fatalf("approved local address was not resolved: %+v %v", result, err)
	}
	plan.Network.RegistrationIPv4 = []string{"192.168.1.101"}
	if _, err := CheckNetwork(t.Context(), plan); err == nil {
		t.Fatal("unexpected registration address accepted")
	}
	plan.Network.ExistingCIDRs = []string{plan.PodCIDR}
	if err := plan.Validate(); err == nil {
		t.Fatal("site CIDR overlap accepted")
	}
}

func TestFleetRebootBoundToBootAndNodeIdentity(t *testing.T) {
	plan := testPlan()
	b := Backup{SHA256: strings.Repeat("a", 64), CapturedAt: time.Now()}
	r := Reboot{PlanSHA: plan.digest(), SnapshotSHA: b.SHA256, Node: plan.Nodes[0].Name, NodeUID: "old-node", Drain: "drain-approved",
		BootID: "1d4ccc02-a58a-460b-a2a1-06fa9f137bb7"}
	if err := r.Validate(plan, b); err != nil {
		t.Fatal(err)
	}
	approved := r.Digest()
	r.BootID = "2d4ccc02-a58a-460b-a2a1-06fa9f137bb7"
	if approved == r.Digest() {
		t.Fatal("reboot approval survived a boot identity change")
	}
	r.BootID = "invalid"
	if err := r.Validate(plan, b); err == nil {
		t.Fatal("invalid boot identity accepted")
	}
}
