package kvmapp

import (
	"github.com/birdordev/plumego/x/openapi"
)

func OpenAPIHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	kvmProvisioningHints(hints, operation)
	kvmInventoryHints(hints, operation)
	kvmEvacuationInventoryHints(hints, operation)
	kvmVolumeCleanupHints(hints, operation)
	kvmVMHints(hints, operation)
	kvmMaintenanceWindowHints(hints, operation)
	body := func(description string, properties map[string]openapi.Schema) *openapi.RequestBody {
		return &openapi.RequestBody{Required: true, Description: description,
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}}}}
	}
	budgets := map[string]openapi.Schema{"vcpu": openapi.Integer, "memory_mib": openapi.Integer, "disk_mib": openapi.Integer, "gpu": openapi.Integer}

	register := operation("registerKVMHost", "201", "The registered host. It becomes available for placement after its first valid capacity report.", true)
	register.Body = body("Admins register the host UUID, agent service principal, failure domain, networks, and the host-local storage pool.", map[string]openapi.Schema{
		"id": openapi.String, "uuid": openapi.String, "agent": openapi.String, "failure_domain": openapi.String,
		"networks": {Type: "array", Items: &openapi.String}, "storage_pool": openapi.String, "gpu_model": openapi.String,
		"shared_storage_pool_id": openapi.String,
	})

	change := operation("changeKVMHost", "200", "The updated host", true)
	change.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	change.Responses["412"] = openapi.Response{Description: "The current host management revision is required"}
	change.Responses["409"] = openapi.Response{Description: "The requested transition is blocked, including resume during planned maintenance"}
	change.Body = body("Admins perform drain, resume, or rebind. Rebind requires a new agent service principal.", map[string]openapi.Schema{
		"action": openapi.String, "agent": openapi.String,
	})
	fence := operation("changeKVMHostFence", "200", "Transition the fence state by host revision and record evidence", true)
	fence.Params = change.Params
	fence.Responses["412"] = change.Responses["412"]
	fence.Body = body("Admins request or request-rejoin; an independent reviewer confirms, approves rejoin, or rejects rejoin. Confirm and request-rejoin require an on-site evidence digest; request-rejoin also needs a replacement agent.",
		map[string]openapi.Schema{"action": openapi.String, "uuid": openapi.String,
			"evidence_sha256": openapi.String, "replacement_agent": openapi.String})
	hints["POST "+kvmHostFenceRoute] = fence
	history := operation("getKVMHostFence", "200", "Current host state and fence evidence ordered by descending revision. snapshot_revision fixes the history range across pages. Returns next when more records follow.", false)
	history.Params = []openapi.Param{
		{Name: "after", In: "query", Description: "The next returned by the previous page for this host", Schema: openapi.String},
		{Name: "limit", In: "query", Description: "1 to 100, default 20", Schema: openapi.Integer},
	}
	event := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"revision": openapi.Integer, "generation": openapi.Integer, "actor": openapi.String, "action": openapi.String,
		"evidence_sha256": openapi.String, "replacement_agent": openapi.String,
		"occurred_at": {Type: "string", Format: "date-time"},
	}}
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"host": {Type: "object"}, "events": {Type: "array", Items: &event},
		"snapshot_revision": openapi.Integer, "next": openapi.String,
	}}
	response := history.Responses["200"]
	response.Content = map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}},
	}
	history.Responses["200"] = response
	history.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters"}
	history.Responses["412"] = openapi.Response{Description: "The cursor does not match this host or the history snapshot is unavailable"}
	hints["GET "+kvmHostFenceRoute] = history
	work := operation("listKVMHostFenceWork", "200", "VM tasks blocking host re-admission and evacuation records still awaiting on-site cleanup", false)
	work.Params = []openapi.Param{
		{Name: "after", In: "query", Description: "The next returned by the previous page for the current fence generation", Schema: openapi.String},
		{Name: "limit", In: "query", Description: "default 50, maximum 100", Schema: openapi.Integer},
	}
	work.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters"}
	work.Responses["412"] = openapi.Response{Description: "The pagination cursor does not match the current host or fence generation"}
	hints["GET "+kvmHostFenceWorkRoute] = work
	cleanup := operation("confirmKVMEvacuationCleanup", "200", "Register source domain and network cleanup evidence to clear the evacuation's re-admission block", true)
	cleanup.Params = change.Params
	cleanup.Responses["412"] = change.Responses["412"]
	cleanup.Body = body("An independent reviewer submits the still-fenced source host revision, VM ID, evacuation ID, and the on-site cleanup evidence digest.", map[string]openapi.Schema{
		"vm_id": openapi.String, "migration_id": openapi.String, "evidence_sha256": openapi.String,
	})
	hints["POST "+kvmEvacuationCleanupRoute] = cleanup
	batch := operation("requestKVMEvacuationBatch", "202", "Atomically accept an evacuation batch for one source host, with each VM reviewed independently", true)
	batch.Params = change.Params
	batch.Responses["409"] = openapi.Response{Description: "At least one VM or candidate target does not meet this batch's requirements"}
	batch.Responses["412"] = openapi.Response{Description: "The current source host fence generation, management revision, and each VM's revision are required"}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"vm_id": openapi.String, "vm_revision": openapi.Integer, "image_id": openapi.String, "evidence_sha256": openapi.String,
		"require_verified_backup": {Type: "boolean"},
	}}
	batch.Body = body("Submit 1 to 16 VMs from the same source host, each with its backup and on-site evidence.", map[string]openapi.Schema{
		"batch_id": openapi.String, "source_fence_generation": openapi.Integer, "items": {Type: "array", Items: &item},
	})
	hints["POST "+kvmEvacuationBatchesRoute] = batch
	hints["GET "+kvmEvacuationBatchRoute] = operation("getKVMEvacuationBatch", "200", "The batch receipt and the current review and cleanup status of each VM", false)

	plan := operation("armKVMEvacuationPlan", "201", "Register an evacuation plan activated by an independent fence confirmation", true)
	plan.Params = change.Params
	plan.Responses["409"] = openapi.Response{Description: "The fence is already confirmed, plan members are duplicated, or the resource state does not meet the requirements"}
	plan.Responses["412"] = openapi.Response{Description: "The current host and per-VM revisions are required"}
	plan.Body = body("Project admins register 1 to 16 VMs from the same source host, each VM's revision, backup, and evidence digest.",
		map[string]openapi.Schema{"plan_id": openapi.String, "items": {Type: "array", Items: &item}})
	hints["POST "+kvmEvacuationPlansRoute] = plan
	hints["GET "+kvmEvacuationPlanRoute] = operation("getKVMEvacuationPlan", "200", "Read the plan and its submitted, retried, or failed status", false)
	cancel := operation("cancelKVMEvacuationPlan", "200", "Withdraw a plan that has not yet submitted an evacuation batch", true)
	delete(cancel.Responses, "413")
	delete(cancel.Responses, "415")
	cancel.Responses["409"] = openapi.Response{Description: "The plan has already been submitted or terminated"}
	hints["DELETE "+kvmEvacuationPlanRoute] = cancel

	report := operation("reportKVMCapacity", "200", "The successfully received host observation", true)
	report.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	report.Responses["412"] = openapi.Response{Description: "The agent generation, report sequence, replayed content, or domain evidence does not match"}
	report.Body = body("A bound agent sends the host UUID, generation, monotonic report sequence, and capacity.", map[string]openapi.Schema{
		"uuid": openapi.String, "generation": openapi.Integer, "sequence": openapi.Integer,
		"capacity": {Type: "object", Properties: budgets},
		"shared_storage": {Type: "object", Properties: map[string]openapi.Schema{
			"id": openapi.String, "server": openapi.String, "export": openapi.String,
		}},
		"inventory": {Type: "object", Properties: map[string]openapi.Schema{
			"host_revision": openapi.Integer, "domains": {Type: "array", Items: &openapi.String}, "boot_id_sha256": openapi.String,
		}},
	})
	inventory := operation("lookupKVMVMInventory", "200", "Bound domains found on the current host", true)
	inventory.Security = report.Security
	inventory.Responses["412"] = openapi.Response{Description: "The host agent generation has changed"}
	inventory.Body = body("Batch-verify up to 256 libvirt UUIDs against the host.", map[string]openapi.Schema{
		"uuid": openapi.String, "generation": openapi.Integer, "domains": {Type: "array", Items: &openapi.String},
	})

	reserve := operation("reserveKVMPlacement", "201", "Atomic capacity reservation. The same idempotency key and parameters return the original reservation.", true)
	reserve.Params = []openapi.Param{{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String}}
	reserve.Responses["409"] = openapi.Response{Description: "Capacity or placement policy cannot be satisfied, or the idempotency key is already used with different parameters"}
	reserve.Body = body("Optional placement_group has id and policy. Use affinity for one host or anti-affinity for distinct failure domains. Evacuation inherits the VM's group.", map[string]openapi.Schema{
		"vcpu": openapi.Integer, "memory_mib": openapi.Integer, "disk_mib": openapi.Integer, "gpu": openapi.Integer,
		"network": openapi.String, "storage_pool": openapi.String, "gpu_model": openapi.String, "ttl_seconds": openapi.Integer,
		"required_host": openapi.String, "failure_domain": openapi.String, "excluded_failure_domain": openapi.String,
		"ipv4": openapi.String, "evacuation_vm_id": openapi.String,
		"shared_storage_pool_id": openapi.String,
		"placement_group": {Type: "object", Properties: map[string]openapi.Schema{
			"id": openapi.String, "policy": openapi.String,
		}},
	})

	storage := operation("registerKVMSharedStorage", "201", "Register a project site-specific NFSv4 export and disk budget", true)
	storage.Body = body("Admins specify the canonical server IPv4, export path, pool ID, and capacity limit.", map[string]openapi.Schema{
		"id": openapi.String, "server": openapi.String, "export": openapi.String, "capacity_mib": openapi.Integer,
	})
	hints["POST "+kvmSharedStoragePoolsRoute] = storage
	getStorage := operation("getKVMSharedStorage", "200", "Shared pool identity, budget, current reservations, and retained volume usage", false)
	getStorage.Responses["400"] = openapi.Response{Description: "Invalid storage usage query option"}
	getStorage.Params = []openapi.Param{{Name: "usage", In: "query", Description: "Includes usage by default; false reads only identity and budget", Schema: openapi.Schema{Type: "boolean"}}}
	hints["GET "+kvmSharedStoragePoolRoute] = getStorage

	image := operation("registerKVMBootImage", "201", "Immutable raw image for a project site", true)
	image.Body = body("Register the local raw image's ID, SHA-256, and exact byte size.", map[string]openapi.Schema{
		"image_id": openapi.String, "image_sha256": openapi.String, "image_size_bytes": openapi.Integer,
	})
	image.Responses["409"] = openapi.Response{Description: "An image with the same ID is already registered"}
	hints["POST "+kvmBootImagesRoute] = image
	hints["GET "+kvmBootImageRoute] = operation("getKVMBootImage", "200", "Image verification info for a project site", false)
	hints["GET "+kvmHostImageRoute] = operation("getKVMHostImage", "200", "The local image receipt for the current host generation and its validity window", false)
	checkImage := operation("checkKVMHostImage", "200", "A bound agent reads the image directory fingerprint and receipt revision", true)
	checkImage.Security = report.Security
	checkImage.Responses["412"] = openapi.Response{Description: "The agent generation has changed"}
	checkImage.Body = body("Verify the host UUID and agent generation before transfer or verification.", map[string]openapi.Schema{
		"uuid": openapi.String, "generation": openapi.Integer,
	})
	hints["POST "+kvmHostImageCheckRoute] = checkImage
	reportImage := operation("reportKVMHostImage", "200", "Write the image verification result. Replaying the same revision and state returns the original receipt.", true)
	reportImage.Security = report.Security
	reportImage.Responses["412"] = openapi.Response{Description: "The agent generation or receipt revision has changed"}
	reportImage.Body = body("A bound agent reports verified or missing, plus the exact directory fingerprint and the last read revision.", map[string]openapi.Schema{
		"uuid": openapi.String, "generation": openapi.Integer, "revision": openapi.Integer, "state": openapi.String,
		"image_sha256": openapi.String, "image_size_bytes": openapi.Integer,
	})
	hints["PUT "+kvmHostImageRoute] = reportImage

	pool := operation("registerKVMIPv4Pool", "201", "Immutable IPv4 address pool for a registered project site network", true)
	pool.Body = body("Contains the canonical IPv4 subnet, gateway, and static address range.", map[string]openapi.Schema{
		"network": openapi.String, "subnet": openapi.String, "gateway": openapi.String,
		"first_ip": openapi.String, "last_ip": openapi.String,
	})
	pool.Responses["409"] = openapi.Response{Description: "The address pool is already registered or the network still has active reservations"}
	hints["POST "+kvmIPv4PoolsRoute] = pool
	hints["GET "+kvmIPv4PoolRoute] = operation("getKVMIPv4Pool", "200", "The IPv4 address pool for a project site network", false)

	hostPool := operation("getKVMHostDHCPPlan", "200", "The project site address pool a bound host may configure", true)
	hostPool.Security = report.Security
	hostPool.Responses["412"] = openapi.Response{Description: "The host agent generation has changed"}
	hostPool.Body = body("Submit the current bound host's UUID and agent generation.", map[string]openapi.Schema{
		"uuid": openapi.String, "generation": openapi.Integer,
	})
	hints["POST "+kvmHostIPv4PoolRoute] = hostPool

	hints["POST "+kvmHostsRoute] = register
	hints["GET "+kvmHostRoute] = operation("getKVMHost", "200", "Project host and its most recent capacity observation", false)
	hints["GET "+kvmHostMaintenanceRoute] = kvmHostMaintenanceHint(operation)
	hints["PATCH "+kvmHostRoute] = change
	hints["PUT "+kvmCapacityRoute] = report
	hints["POST "+kvmVMInventoryRoute] = inventory
	hints["POST "+kvmPlacementsRoute] = reserve
	hints["GET "+kvmPlacementRoute] = operation("getKVMPlacement", "200", "Project placement record and current validity", false)
	hints["DELETE "+kvmPlacementRoute] = operation("releaseKVMPlacement", "200", "The record after release. Expired or released records are returned with their current state.", true)
}
