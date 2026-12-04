package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterNamespacePoliciesRoute = AssetsRoute + "/kubernetes-clusters/:asset/namespace-policies"

func ClusterNamespacePoliciesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterNamespacePolicies,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterNamespacePoliciesPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterNamespacePoliciesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	label := openapi.String
	scope := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"scope": openapi.String, "operator": openapi.String, "values": {Type: "array", Items: &label},
	}}
	usage := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"resource": openapi.String, "configured": openapi.String, "hard": openapi.String, "used": openapi.String, "state": openapi.String,
	}}
	limit := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"resource": openapi.String, "min": openapi.String, "max": openapi.String, "default": openapi.String,
		"default_request": openapi.String, "max_limit_request_ratio": openapi.String,
	}}
	limitRange := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"type": openapi.String, "resources": {Type: "array", Items: &limit},
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String, "kind": openapi.String,
		"quota": {Type: "object", Properties: map[string]openapi.Schema{
			"scopes": {Type: "array", Items: &label}, "scope_selector": {Type: "array", Items: &scope},
			"resources": {Type: "array", Items: &usage},
		}},
		"limit_range": {Type: "array", Items: &limitRange},
	}}
	return clusterSnapshotOpenAPI("readProjectClusterNamespacePolicies", "namespace resource quotas and limit ranges", "policies", item, readAuth)
}
