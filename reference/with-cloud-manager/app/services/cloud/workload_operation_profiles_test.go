package cloud

import (
	"testing"

	"with-cloud-manager/internal/provider/kubernetes"
)

func TestWorkloadWriterUsesReaderManagementNetworks(t *testing.T) {
	reader := kubernetes.Config{Endpoint: "https://cluster.example", CA: "fixture-CA", Token: "reader",
		IdentityNamespace: "anchor", IdentityUID: "anchor-fixture-uid", Namespaces: []string{"dev"},
		EndpointNetworks: []string{"10.0.0.0/24", "fd00::/64"}}
	for _, tc := range []struct {
		name     string
		networks []string
		allowed  bool
	}{
		{name: "equivalent", networks: []string{"fd00:0000::/64", "10.0.0.0/24"}, allowed: true},
		{name: "omitted"},
		{name: "empty", networks: []string{}},
		{name: "broader", networks: []string{"10.0.0.0/16", "fd00::/64"}},
		{name: "different", networks: []string{"10.0.1.0/24", "fd00::/64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := reader
			writer.Token, writer.EndpointNetworks = "writer", tc.networks
			if got := workloadWriteBindingMatches(reader, writer); got != tc.allowed {
				t.Fatalf("workload writer network boundary was accepted = %t, want %t", got, tc.allowed)
			}
		})
	}
}
