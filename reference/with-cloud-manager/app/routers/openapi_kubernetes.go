package routers

import "github.com/birdordev/plumego/x/openapi"

func nodeDrainHint(receipt func(string, string) openapi.Op, submit openapi.Op) openapi.Op {
	op := receipt("drainKubernetesNode", "Durably accept a cordoned Kubernetes node drain plan with independent approval and sequential Pod eviction.")
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current cluster ownership revision and cordoned node snapshot required"}
	op.Responses["429"] = submit.Responses["429"]
	pod := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"namespace": openapi.String, "name": openapi.String, "uid": openapi.String,
		"storage_fingerprint": openapi.String,
	}}
	op.Body = &openapi.RequestBody{Required: true, Description: "Bind the cordoned node, its current snapshot, the live preflight fingerprint, and every approved candidate Pod UID. For each Pod, copy storage_fingerprint when present in preflight.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "snapshot": {Type: "string", Format: "uuid"},
			"uid": openapi.String, "name": openapi.String, "fingerprint": openapi.String, "pods": {Type: "array", Items: &pod},
		}}}}}
	return op
}

func nodeSchedulingHint(receipt func(string, string) openapi.Op, submit openapi.Op) openapi.Op {
	op := receipt("setKubernetesNodeScheduling", "Durably accept a scheduling state change on an owned self-managed cluster node for independent approval.")
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current cluster ownership revision, node snapshot and node state required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{Required: true, Description: "Supply the cluster, snapshot, node UID and name, and the desired unschedulable flag. If-Match uses the parent cluster ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "snapshot": {Type: "string", Format: "uuid"},
			"uid": openapi.String, "name": openapi.String, "unschedulable": openapi.Boolean,
		}}}}}
	return op
}

func kubernetesMutationHints(receipt func(string, string) openapi.Op, submit openapi.Op) (openapi.Op, openapi.Op) {
	bind := func(op openapi.Op, description string, properties map[string]openapi.Schema) openapi.Op {
		op.Params = submit.Params
		op.Responses["412"] = openapi.Response{Description: "Current parent cluster ownership revision and workload snapshot required"}
		op.Responses["429"] = submit.Responses["429"]
		fields := map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "snapshot": {Type: "string", Format: "uuid"},
			"uid": openapi.String, "namespace": openapi.String, "kind": openapi.String, "name": openapi.String,
		}
		for key, schema := range properties {
			fields[key] = schema
		}
		op.Body = &openapi.RequestBody{Required: true, Description: description,
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: fields}}}}
		return op
	}
	scale := bind(receipt("scaleKubernetesWorkload", "Durably accepted manual replica adjustment. Dispatch requires independent approval and confirmation that no HPA manages the target."),
		"Provide the workload target and a replica count between 0 and 100. Zero requires explicit Worker permission and retained volume claims for StatefulSet. If-Match uses the parent cluster ownership revision.",
		map[string]openapi.Schema{"replicas": openapi.Integer})
	restart := bind(receipt("restartKubernetesWorkload", "Durably accepted rolling restart. Independent approval and a conditional patch are required. Completion requires observed Pod convergence."),
		"Provide a current Deployment or StatefulSet snapshot with an observed generation and 1 to 100 replicas. If-Match uses the parent cluster ownership revision.", nil)
	return scale, restart
}

func cronJobSuspensionHint(receipt func(string, string) openapi.Op, submit openapi.Op) openapi.Op {
	op := receipt("setKubernetesCronJobSuspension", "Durably accepted CronJob scheduling change requiring independent approval")
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current cluster ownership, workload snapshot, CronJob generation and site version required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{Required: true, Description: "All fields are required. If-Match uses the owning cluster asset revision. Resuming can trigger missed schedules.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"snapshot": {Type: "string", Format: "uuid"}, "uid": openapi.String, "namespace": openapi.String,
				"name": openapi.String, "suspended": {Type: "boolean"}},
		}}}}
	return op
}
