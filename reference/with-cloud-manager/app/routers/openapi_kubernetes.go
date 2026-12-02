package routers

import "github.com/birdordev/plumego/x/openapi"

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
