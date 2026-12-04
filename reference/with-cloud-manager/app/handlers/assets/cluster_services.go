package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterServicesRoute = AssetsRoute + "/kubernetes-clusters/:asset/services"

func ClusterServicesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterServices,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterServicesPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterServicesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	port := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"name": openapi.String, "protocol": openapi.String, "port": openapi.Integer, "node_port": openapi.Integer,
	}}
	service := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String, "type": openapi.String,
		"headless": openapi.Boolean, "publish_not_ready_addresses": openapi.Boolean,
		"external_ip_count": openapi.Integer, "load_balancer_ingress_count": openapi.Integer,
		"ports": {Type: "array", Items: &port},
		"endpoints": {Type: "object", Properties: map[string]openapi.Schema{
			"slices": openapi.Integer, "unverified_slices": openapi.Integer, "addresses": openapi.Integer,
			"ready": openapi.Integer, "terminating": openapi.Integer,
		}},
	}}
	return clusterSnapshotOpenAPI("readProjectClusterServices", "services and verified endpoint counts in authorized namespaces", "services", service, readAuth)
}
