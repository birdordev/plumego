package routers

import "github.com/birdordev/plumego/x/openapi"

func bucketPublicAccessBlockEnableOpenAPI(op, submit openapi.Op) openapi.Op {
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current bucket ownership revision and matching public access block observation required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{Required: true,
		Description: "Supply account, asset_id including the bucket creation time, and current_state. OSS accepts disabled. OBS accepts disabled or partial. The target is enabled for all vendor switches.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{
				"account": openapi.String, "asset_id": openapi.String, "current_state": openapi.String,
			},
		}}},
	}
	return op
}
