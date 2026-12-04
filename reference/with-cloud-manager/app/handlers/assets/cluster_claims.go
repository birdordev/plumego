package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterClaimsRoute = AssetsRoute + "/kubernetes-clusters/:asset/claims"

func ClusterClaimsHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterClaims,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterClaimsPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterClaimsOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	mode := openapi.String
	claim := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String,
		"phase": openapi.String, "deleting": openapi.Boolean, "storage_class": openapi.String,
		"requested_storage": openapi.String, "capacity": openapi.String, "volume_mode": openapi.String,
		"access_modes": {Type: "array", Items: &mode},
		"volume": {Type: "object", Properties: map[string]openapi.Schema{
			"name": openapi.String, "node_bound": openapi.Boolean, "reclaim_policy": openapi.String,
		}},
	}}
	return clusterSnapshotOpenAPI("readProjectClusterClaims", "persistent volume claims in authorized namespaces", "claims", claim, readAuth)
}
