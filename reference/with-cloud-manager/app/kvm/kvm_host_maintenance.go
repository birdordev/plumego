package kvmapp

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
)

const kvmHostMaintenanceRoute = kvmHostRoute + "/maintenance-readiness"

func (h kvmHTTP) hostMaintenance(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	result, err := h.store.ReadHostMaintenance(ctx, token, scope, site, router.Param(r, "host"))
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, result)
	return nil
}

func kvmHostMaintenanceHint(operation func(string, string, string, bool) openapi.Op) openapi.Op {
	op := operation("getKVMHostMaintenance", "200", "Point-in-time planned maintenance readiness from the current host report and control-plane workload.", false)
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	data := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"host_revision": openapi.Integer, "host_generation": openapi.Integer, "draining": {Type: "boolean"},
		"fence_state": openapi.String, "checked_at": stamp, "empty_inventory_at": stamp,
		"active_vms": openapi.Integer, "open_placements": openapi.Integer, "live_migrations": openapi.Integer,
		"cold_migrations": openapi.Integer, "evacuation_cleanup": openapi.Integer, "volume_cleanups": openapi.Integer,
		"ready": {Type: "boolean"}, "active_maintenance_id": openapi.String,
		"boot_observed": openapi.Boolean, "reboot_required": openapi.Boolean, "reboot_armed": openapi.Boolean, "reboot_observed": openapi.Boolean,
	}}
	response := op.Responses["200"]
	response.Content = map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": data}}},
	}
	op.Responses["200"] = response
	return op
}
