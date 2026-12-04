package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterWorkloadPoliciesRoute = AssetsRoute + "/kubernetes-clusters/:asset/workload-policies"

func ClusterWorkloadPoliciesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterWorkloadPolicies,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterWorkloadPoliciesPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterWorkloadPoliciesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	status := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"allowed": openapi.Integer, "current_healthy": openapi.Integer,
		"desired_healthy": openapi.Integer, "expected_pods": openapi.Integer,
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String, "kind": openapi.String,
		"observed": {Type: "boolean"},
		"autoscaler": {Type: "object", Properties: map[string]openapi.Schema{
			"target_api_version": openapi.String, "target_kind": openapi.String, "target_name": openapi.String,
			"min_replicas": openapi.Integer, "max_replicas": openapi.Integer,
			"current_replicas": openapi.Integer, "desired_replicas": openapi.Integer,
		}},
		"disruption_budget": {Type: "object", Properties: map[string]openapi.Schema{
			"selector": openapi.String, "min_available": openapi.String, "max_unavailable": openapi.String,
			"unhealthy_eviction_policy": openapi.String, "status": status,
		}},
	}}
	return clusterSnapshotOpenAPI("readProjectClusterWorkloadPolicies", "horizontal autoscalers and pod disruption budgets", "policies", item, readAuth)
}
