package localruntime

import (
	"os"
	"slices"
	"testing"
)

func TestKubernetesWorkloadProjection(t *testing.T) {
	if !(Resource{ID: "kube:cluster", Kind: "kubernetes-cluster", Name: "site", Runtime: "v1.34.11+k3s1", State: "running"}).valid() {
		t.Fatal("K3s version or cluster resource was rejected")
	}
	if (Resource{ID: "kube:cluster", Kind: "kubernetes-cluster", Name: "site", Runtime: "not-a-version", State: "running"}).valid() {
		t.Fatal("invalid Kubernetes version was accepted")
	}
}

func TestLivePrivateKubernetesInventory(t *testing.T) {
	path := os.Getenv("CMP_TEST_PRIVATE_KUBERNETES_PROFILE")
	if path == "" {
		t.Skip("requires the dedicated private Kubernetes reader profile")
	}
	items, err := collectRuntime(t.Context(), collectorConfig{KubernetesProfiles: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"private-k3s", "cmp-private", "accepted"} {
		if !slices.ContainsFunc(items, func(item Resource) bool { return item.Name == expected }) {
			t.Fatalf("missing %s: %+v", expected, items)
		}
	}
	if slices.ContainsFunc(items, func(item Resource) bool { return item.Name == "excluded" }) ||
		!slices.ContainsFunc(items, func(item Resource) bool { return item.Kind == "kubernetes-node" && item.CPUMilli > 0 }) {
		t.Fatalf("bad node capacity or cross-namespace result: %+v", items)
	}
	source, err := loadKubernetesSource(path)
	if err != nil {
		t.Fatal(err)
	}
	unapproved := source
	unapproved.Namespaces = []string{"cmp-excluded"}
	if _, err := collectKubernetes(t.Context(), unapproved); err == nil {
		t.Fatal("an unauthorized namespace was readable")
	}
	unapproved = source
	unapproved.IdentityUID = "mismatch"
	if _, err := collectKubernetes(t.Context(), unapproved); err == nil {
		t.Fatal("a mismatched cluster identity was accepted")
	}
}
