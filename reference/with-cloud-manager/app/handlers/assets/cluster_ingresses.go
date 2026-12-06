package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterIngressesRoute = AssetsRoute + "/kubernetes-clusters/:asset/ingresses"

func ClusterIngressesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterIngresses,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterIngressesPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterIngressesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	host := openapi.String
	route := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"host": openapi.String, "path": openapi.String, "path_type": openapi.String, "default_backend": openapi.Boolean,
		"service": {Type: "object", Properties: map[string]openapi.Schema{
			"name": openapi.String, "port_name": openapi.String, "port": openapi.Integer, "service_uid": openapi.String, "state": openapi.String,
			"publish_not_ready_addresses": openapi.Boolean,
			"endpoints": {Type: "object", Properties: map[string]openapi.Schema{
				"slices": openapi.Integer, "unverified_slices": openapi.Integer, "addresses": openapi.Integer,
				"ready": openapi.Integer, "terminating": openapi.Integer,
			}},
		}},
		"resource": {Type: "object", Properties: map[string]openapi.Schema{
			"api_group": openapi.String, "kind": openapi.String, "name": openapi.String,
		}},
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String, "class_name": openapi.String,
		"class_observation": {Type: "object", Properties: map[string]openapi.Schema{
			"state": openapi.String, "uid": openapi.String, "controller": openapi.String,
			"default": openapi.Boolean, "parameters_scope": openapi.String,
		}},
		"tls_configured": openapi.Boolean, "tls_hosts": {Type: "array", Items: &host},
		"load_balancer_ingress_count": openapi.Integer, "routes": {Type: "array", Items: &route},
	}}
	return clusterSnapshotOpenAPI("readProjectClusterIngresses", "ingress class and route observations", "ingresses", item, readAuth)
}
