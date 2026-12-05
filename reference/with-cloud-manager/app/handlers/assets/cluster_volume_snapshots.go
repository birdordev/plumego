package assets

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

const ClusterVolumeSnapshotsRoute = AssetsRoute + "/kubernetes-clusters/:asset/volume-snapshots"

func ClusterVolumeSnapshotsHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(clusterSnapshotQuery, store.ReadClusterVolumeSnapshots,
		func(w http.ResponseWriter, r *http.Request, result inventory.ClusterVolumeSnapshotsPage) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ClusterVolumeSnapshotsOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	content := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"name": openapi.String, "driver": openapi.String, "deletion_policy": openapi.String,
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"uid": openapi.String, "namespace": openapi.String, "name": openapi.String,
		"snapshot_class": openapi.String, "source_claim": openapi.String, "state": openapi.String,
		"restore_size": openapi.String, "content": content,
	}}
	return clusterSnapshotOpenAPI("readProjectClusterVolumeSnapshots", "CSI volume snapshots and verified content bindings", "snapshots", item, readAuth)
}
