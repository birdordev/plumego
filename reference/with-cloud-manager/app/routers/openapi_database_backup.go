package routers

import "github.com/birdordev/plumego/x/openapi"

func databaseBackupCreateOpenAPI(op, submit openapi.Op) openapi.Op {
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current database ownership revision and visible inventory required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{
		Required:    true,
		Description: "Supply account, region, and asset_id for a managed Huawei RDS MySQL or PostgreSQL instance. The server assigns a unique backup name.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type:       "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String, "asset_id": openapi.String},
		}}},
	}
	return op
}
