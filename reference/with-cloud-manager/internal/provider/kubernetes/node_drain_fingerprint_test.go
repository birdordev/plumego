package kubernetes

import (
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestNodeDrainForecastPreservesExistingFingerprints(t *testing.T) {
	const identity = "kubernetes-site:anchor-uid:dev-local"
	const schedulable = "bf2630207612b2f04387589929f19bbecc7d1f2158d1944173165be2b1b34834"
	const cordoned = "94d4669937045f6ed1fa363d0981f9df7ca7fed0b739ce9ad00f51d81ed81fc2"
	preview := provider.NodeDrainPreview{
		Node: provider.NodeDrainTarget{UID: "node-uid", Name: "worker-01"},
		Pods: []provider.NodeDrainPod{{Namespace: "lab", Name: "web", UID: "pod-uid", Disposition: provider.DrainEligible}},
	}
	if err := bindDrainPreview(identity, &preview); err != nil || preview.Cordoned ||
		preview.Fingerprint != schedulable || preview.AfterCordonFingerprint != cordoned {
		t.Fatalf("forecast altered the observed preview or v1 fingerprint: %+v %v", preview, err)
	}
	preview.Cordoned = true
	if err := bindDrainPreview(identity, &preview); err != nil || preview.Fingerprint != cordoned || preview.AfterCordonFingerprint != "" {
		t.Fatalf("cordoned preview did not match the forecast: %+v %v", preview, err)
	}
	preview.Pods[0].Reason = "unhealthy_eviction_always_allow"
	if err := bindDrainPreview(identity, &preview); err != nil || preview.Fingerprint == cordoned {
		t.Fatalf("fingerprint did not bind the reason for an eligible pod: %+v %v", preview, err)
	}
	preview.Pods[0].Disposition, preview.Pods[0].Reason = provider.DrainBlocked, "disruption_budget_exhausted"
	if err := bindDrainPreview(identity, &preview); err != nil || preview.Fingerprint == cordoned {
		t.Fatalf("forecast matched a different disruption budget decision: %+v %v", preview, err)
	}
}
