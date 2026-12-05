package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterStorageClassesRoute = AssetsRoute + "/kubernetes-clusters/:asset/storage-classes"

func ClusterStorageClassesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterStorageClasses,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterStorageClassesPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterStorageClassesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	boolean := openapi.Schema{Type: "boolean"}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "name": openapi.String, "provisioner": openapi.String,
		"reclaim_policy":      openapi.String,
		"volume_binding_mode": openapi.String,
		"default":             boolean, "allow_expansion": boolean, "topology_limited": boolean,
	}}
	return clusterSnapshotOpenAPI("readProjectClusterStorageClasses", "storage classes and provisioning policy summaries", "classes", item, readAuth)
}
