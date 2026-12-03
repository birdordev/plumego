package kvmapp

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/kvm"
)

const kvmHostMaintenanceWindowsRoute = kvmHostRoute + "/maintenance-windows"
const kvmHostMaintenanceWindowRoute = kvmHostMaintenanceWindowsRoute + "/:maintenance"
const kvmHostMaintenanceFinishRoute = kvmHostMaintenanceWindowRoute + "/finish"

func (h kvmHTTP) startHostMaintenanceWindow(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	revision, ok := transport.AccountRevision(r)
	if !ok {
		return kvm.ErrStale
	}
	var input kvm.HostMaintenanceWindowInput
	if err := decodeKVMBody(r, &input, 1024); err != nil {
		return err
	}
	window, err := h.store.StartHostMaintenanceWindow(ctx, token, scope, site, router.Param(r, "host"), revision, input)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusCreated, window)
	return nil
}

func (h kvmHTTP) getHostMaintenanceWindow(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	window, err := h.store.GetHostMaintenanceWindow(ctx, token, scope, site, router.Param(r, "host"), router.Param(r, "maintenance"))
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, window)
	return nil
}

func (h kvmHTTP) finishHostMaintenanceWindow(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	revision, ok := transport.AccountRevision(r)
	if !ok {
		return kvm.ErrStale
	}
	window, err := h.store.FinishHostMaintenanceWindow(ctx, token, scope, site, router.Param(r, "host"), router.Param(r, "maintenance"), revision)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, window)
	return nil
}

func kvmMaintenanceWindowHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	window := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "started_by": openapi.String, "started_at": stamp, "started_revision": openapi.Integer,
		"started_generation": openapi.Integer, "start_empty_inventory_at": stamp,
		"finished_by": openapi.String, "finished_at": stamp, "finished_revision": openapi.Integer,
		"finished_generation": openapi.Integer, "finish_empty_inventory_at": stamp,
		"require_reboot": openapi.Boolean, "start_boot_id_sha256": openapi.String, "finish_boot_id_sha256": openapi.String,
		"reboot_armed_at": stamp, "armed_boot_id_sha256": openapi.String,
	}}
	describe := func(op openapi.Op, status string, revision bool) openapi.Op {
		response := op.Responses[status]
		response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{"data": window},
		}}}
		op.Responses[status] = response
		if revision {
			op.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
			op.Responses["412"] = openapi.Response{Description: "The current host management revision is required"}
			op.Responses["409"] = openapi.Response{Description: "Maintenance evidence is unavailable or the operation conflicts with the existing window"}
		}
		return op
	}
	start := describe(operation("startKVMHostMaintenanceWindow", "201", "Hold a drained host with current empty inventory. Retrying with the same ID, reboot requirement, actor and revision returns its receipt.", true), "201", true)
	start.Body = &openapi.RequestBody{Required: true, Description: "Set require_reboot to true to require a current boot observation at start, an in-window baseline, and a new boot at finish.", Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
		Type: "object", Properties: map[string]openapi.Schema{"id": openapi.String, "require_reboot": openapi.Boolean},
	}}}}
	hints["POST "+kvmHostMaintenanceWindowsRoute] = start
	hints["GET "+kvmHostMaintenanceWindowRoute] = describe(operation("getKVMHostMaintenanceWindow", "200", "Read the scoped maintenance receipt and its start and finish evidence.", false), "200", false)
	finish := describe(operation("finishKVMHostMaintenanceWindow", "200", "Finish with fresh empty inventory and satisfy the window's reboot requirement. The host remains drained until resumed separately.", true), "200", true)
	delete(finish.Responses, "413")
	delete(finish.Responses, "415")
	hints["POST "+kvmHostMaintenanceFinishRoute] = finish
}
