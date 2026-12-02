package routers

import "github.com/birdordev/plumego/x/openapi"

func databaseBackupCreateOpenAPI(op, submit openapi.Op) openapi.Op {
	op.Params = submit.Params
	op.Responses["412"] = openapi.Response{Description: "Current database ownership revision and visible inventory required"}
	op.Responses["429"] = submit.Responses["429"]
	op.Body = &openapi.RequestBody{
		Required:    true,
		Description: "Supply account, region, and asset_id for a Tencent Cloud, Alibaba Cloud RDS, or Huawei Cloud RDS MySQL, PostgreSQL, or SQL Server instance. Alibaba Cloud RDS also supports MariaDB. The provider determines the full backup method and evidence available for observation.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type:       "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String, "asset_id": openapi.String},
		}}},
	}
	return op
}
