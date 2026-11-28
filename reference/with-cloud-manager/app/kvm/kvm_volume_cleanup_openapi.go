package kvmapp

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

func kvmVolumeCleanupHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	request := operation("requestKVMVolumeCleanup", "202", "Register cleanup of a retained volume on a released placement", true)
	request.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	request.Responses["412"] = openapi.Response{Description: "The current host revision is required"}
	request.Body = transport.ServiceCatalogBody([]string{"cleanup_id", "backup_image_id", "evidence_sha256"}, false)
	hints["POST "+kvmVolumeCleanupsRoute] = request
	hints["GET "+kvmVolumeCleanupRoute] = operation("getKVMVolumeCleanup", "200", "Read the review, dispatch, and capacity settlement receipts", false)
	list := operation("listKVMVolumeCleanups", "200", "Page through volume cleanups still in progress on a host", false)
	list.Responses["400"] = openapi.Response{Description: "Invalid pagination options"}
	list.Params = []openapi.Param{{Name: "after", In: "query", Schema: openapi.String}, {Name: "limit", In: "query", Schema: openapi.Integer}}
	hints["GET "+kvmHostVolumeCleanupsRoute] = list
	for _, item := range []struct{ route, id, summary string }{
		{kvmRetainedVolumesRoute, "listKVMRetainedVolumes", "Page through a VM's current or historical retained volumes and cleanup records, showing the original host and backup size constraints."},
		{kvmVolumeCleanupsRoute, "listKVMVolumeCleanupHistory", "Page through cleanup history for a placement, most recent request first."},
	} {
		op := operation(item.id, "200", item.summary, false)
		op.Params = list.Params
		op.Responses["400"] = list.Responses["400"]
		hints["GET "+item.route] = op
	}
	review := operation("reviewKVMVolumeCleanup", "200", "Independently approve, or close the cleanup before dispatch", true)
	review.Params = request.Params
	review.Responses["412"] = openapi.Response{Description: "The current cleanup revision is required"}
	review.Body = transport.ServiceCatalogBody([]string{"decision"}, false)
	hints["POST "+kvmVolumeCleanupRoute+"/review"] = review
	resolve := operation("resolveFencedKVMVolumeCleanup", "200", "After confirming the fence, settle an unknown deletion outcome with on-site evidence", true)
	resolve.Params = request.Params
	resolve.Responses["412"] = review.Responses["412"]
	resolve.Body = transport.ServiceCatalogBody([]string{"observed", "evidence_sha256", "second_evidence_sha256"}, false)
	hints["POST "+kvmVolumeCleanupRoute+"/resolve"] = resolve
	agent := operation("applyKVMVolumeCleanupCommand", "200", "The bound agent claims a deletion and reports whether the volume exists", true)
	agent.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	agent.Responses["412"] = openapi.Response{Description: "The agent generation or cleanup revision is stale"}
	agent.Body = transport.ServiceCatalogBody([]string{"uuid", "action", "pool_sha256"}, false)
	agent.Body.Content["application/json"].Schema.Properties["generation"] = openapi.Integer
	agent.Body.Content["application/json"].Schema.Properties["revision"] = openapi.Integer
	hints["POST "+kvmVolumeCleanupAgentRoute] = agent
}
