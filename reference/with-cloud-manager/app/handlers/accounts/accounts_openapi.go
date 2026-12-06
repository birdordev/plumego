package accounts

import (
	"github.com/birdordev/plumego/x/openapi"
)

func InventoryScheduleOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	list := operation("listInventorySchedules", "200", "Inventory, object-bucket configuration, database, Kubernetes, and idle instance collection schedules for the current cloud account. The target_id is the resource ID for a targeted schedule. failures counts consecutive verified failed or throttled attempts under the current credentials since re-enabling the plan. last_failure_reason is a stable code for the latest verified failure, when available. For object-bucket schedules, bucket_batch_rejected counts observations that could not be updated in the last submitted batch.", false)
	list.Params = []openapi.Param{
		{Name: "after", In: "query", Schema: openapi.String, Description: "next returned by the previous page"},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100"},
	}
	list.Responses["400"] = openapi.Response{Description: "invalid pagination parameters"}
	create := operation("registerInventorySchedule", "201", "Register an inventory schedule for a resource scope", true)
	update := operation("changeInventorySchedule", "200", "Update the schedule interval, enabled state, or trigger an immediate run", true)
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "region": openapi.String, "kind": openapi.String, "target_id": openapi.String,
		"interval_seconds": openapi.Integer, "enabled": openapi.Boolean, "alert_on_finding": openapi.Boolean, "revision": openapi.Integer,
		"next_at": {Type: "string", Format: "date-time"}, "failures": openapi.Integer,
		"last_outcome": openapi.String, "last_failure_reason": openapi.String,
		"last_finished_at": {Type: "string", Format: "date-time"}, "bucket_batch_rejected": openapi.Integer,
	}}
	scheduleResponse(&list, "200", openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &item}, "next": openapi.String,
	}})
	scheduleResponse(&create, "201", item)
	scheduleResponse(&update, "200", item)
	for _, op := range []*openapi.Op{&create, &update} {
		op.Responses["409"] = openapi.Response{Description: "the schedule already exists, or the account is not yet readable"}
	}
	create.Body = scheduleBody("region and kind define the scope. Object-bucket configurations must use global. database-backups and database-restore-windows require the region and ID of a visible inventoried instance that supports collection. kubernetes-node-pools, kubernetes-workloads, and kubernetes-workload-watch require the region and target_id of a visible parent cluster with current inventory. kubernetes-nodes, kubernetes-claims, kubernetes-services, kubernetes-ingresses, kubernetes-namespace-policies, kubernetes-workload-policies, kubernetes-network-policies, kubernetes-storage-classes and kubernetes-volume-snapshots require the region and target_id of the anchored self-managed cluster in the account's owning project. instance-idle requires the region and target_id of an inventoried instance owned by the current project and an interval between 3600 and 86400 seconds.", map[string]openapi.Schema{
		"region": openapi.String, "kind": openapi.String, "target_id": openapi.String,
		"interval_seconds": openapi.Integer, "enabled": openapi.Boolean, "alert_on_finding": openapi.Boolean,
	})
	create.Body.Description += " Opt in with alert_on_finding for object-bucket replication, lifecycle, or retention. The default is false."
	update.Body = scheduleBody("An enabled schedule can be re-queued with run_now. Enabling a targeted schedule requires the current target to be visible to the project. For instance-idle, enabling and re-queuing require current instance ownership, and the interval must remain between 3600 and 86400 seconds. Omitting alert_on_finding preserves the setting.", map[string]openapi.Schema{
		"interval_seconds": openapi.Integer, "enabled": openapi.Boolean, "run_now": openapi.Boolean, "alert_on_finding": openapi.Boolean,
	})
	update.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	update.Responses["412"] = openapi.Response{Description: "current schedule version required"}
	hints["GET "+AccountSchedulesRoute] = list
	hints["POST "+AccountSchedulesRoute] = create
	hints["PATCH "+AccountScheduleRoute] = update
}

func scheduleResponse(op *openapi.Op, status string, data openapi.Schema) {
	response := op.Responses[status]
	response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
		Type: "object", Properties: map[string]openapi.Schema{"data": data},
	}}}
	op.Responses[status] = response
}

func scheduleBody(description string, fields map[string]openapi.Schema) *openapi.RequestBody {
	return &openapi.RequestBody{Required: true, Description: description,
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: fields}}}}
}

func AccountInventoryOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, list := range []struct {
		route, id, description string
		fields                 map[string]openapi.Schema
	}{
		{AccountsRoute, "listCloudAccounts", "Metadata for cloud accounts owned by the current project", map[string]openapi.Schema{
			"id": openapi.String, "project": openapi.String, "provider": openapi.String, "mode": openapi.String, "revision": openapi.Integer,
		}},
		{AccountGrantsRoute, "listCloudAccountGrants", "Project sharing grants for the accounts owned by the current project", map[string]openapi.Schema{
			"project": openapi.String, "allow_write": {Type: "boolean"},
		}},
	} {
		op := operation(list.id, "200", list.description, false)
		op.Params = []openapi.Param{
			{Name: "after", In: "query", Schema: openapi.String, Description: "next from the previous page of the same list."},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
		}
		item := openapi.Schema{Type: "object", Properties: list.fields}
		response := op.Responses["200"]
		response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{"data": {Type: "object", Properties: map[string]openapi.Schema{
				"items": {Type: "array", Items: &item}, "next": openapi.String,
			}}},
		}}}
		op.Responses["200"] = response
		op.Responses["400"] = openapi.Response{Description: "invalid pagination parameters"}
		hints["GET "+list.route] = op
	}
}

func AccountRolloutOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	read := operation("getAccountOperationRollout", "200", "Read the operation rollout policy and version for project-owned cloud accounts", false)
	replace := operation("replaceAccountOperationRollout", "200", "Replace the allowlist by region and action. An empty array freezes new dispatches.", true)
	replace.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	replace.Responses["409"] = openapi.Response{Description: "the account provider does not support operation rollout policies"}
	replace.Responses["412"] = openapi.Response{Description: "current policy ETag required"}
	rule := openapi.Schema{Type: "object",
		Properties: map[string]openapi.Schema{"region": openapi.String, "action": openapi.String,
			"copy_direction": openapi.String, "peer_account": openapi.String, "peer_region": openapi.String}}
	replace.Body = &openapi.RequestBody{Required: true, Description: "Each rule contains region and action. For copy-image, optionally provide copy_direction (source or destination), peer_account and peer_region together for an exact directional pair.", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"rules": {Type: "array", Items: &rule},
		}}},
	}}
	hints["GET "+AccountRolloutRoute] = read
	hints["PUT "+AccountRolloutRoute] = replace
}
