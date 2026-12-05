package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterNetworkPoliciesRoute = AssetsRoute + "/kubernetes-clusters/:asset/network-policies"

func ClusterNetworkPoliciesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterNetworkPolicies,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterNetworkPoliciesPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterNetworkPoliciesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	port := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"protocol": openapi.String, "number": openapi.Integer, "end": openapi.Integer, "name": openapi.String,
	}}
	peer := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"namespace_selector": openapi.String, "pod_selector": openapi.String, "address_family": openapi.String, "excluded_cidrs": openapi.Integer,
	}}
	rule := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"ports": {Type: "array", Items: &port}, "peers": {Type: "array", Items: &peer},
	}}
	direction := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"rules": {Type: "array", Items: &rule},
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String, "pod_selector": openapi.String,
		"ingress": direction, "egress": direction,
	}}
	return clusterSnapshotOpenAPI("readProjectClusterNetworkPolicies", "network policy declarations and their rule summaries", "policies", item, readAuth)
}
