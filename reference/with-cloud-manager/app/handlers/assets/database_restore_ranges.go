package assets

import (
	"maps"
	"net/http"
	"net/url"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

func DatabaseRecoveryOpenAPI(submit openapi.Op) openapi.Op {
	op := submit
	op.OperationID = "recoverDatabaseInstance"
	op.Summary = "Request point-in-time recovery of Tencent Cloud, Alibaba Cloud, or Huawei Cloud MySQL to a new instance"
	op.Responses = maps.Clone(submit.Responses)
	op.Responses["202"] = openapi.Response{Description: "Recovery to a new instance is requested and requires independent approval"}
	op.Responses["412"] = openapi.Response{Description: "source asset ownership, the specified snapshot, or the isolated target topology is invalid"}
	properties := make(map[string]openapi.Schema)
	for _, key := range []string{"account", "region", "source_id", "name", "vpc_id", "subnet_id", "security_group_id", "zone", "flavor", "storage_type"} {
		properties[key] = openapi.String
	}
	properties["observed_at"] = openapi.Schema{Type: "string", Format: "date-time"}
	properties["restore_time"] = properties["observed_at"]
	for _, key := range []string{"storage_gib", "cpu", "memory_mib"} {
		properties[key] = openapi.Integer
	}
	op.Body = &openapi.RequestBody{Required: true,
		Description: "If-Match uses the source instance ownership version. The restore time is an RFC 3339 time with timezone. Huawei Cloud supports millisecond precision at most; Tencent Cloud and Alibaba Cloud are accurate to the second. security_group_id is required for Tencent Cloud and Huawei Cloud; cpu and memory_mib are required for Tencent Cloud. The target must be a separate VPC in the same project, matching the Worker configuration.",
		Content:     map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}}}}
	return op
}

func databaseRestoreWindowsQuery(r *http.Request) (inventory.DatabaseAssetQuery, error) {
	if len(r.URL.RawQuery) > 2048 {
		return inventory.DatabaseAssetQuery{}, inventory.ErrInvalidQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(values) != 2 || len(values["account"]) != 1 || len(values["region"]) != 1 {
		return inventory.DatabaseAssetQuery{}, inventory.ErrInvalidQuery
	}
	return inventory.DatabaseAssetQuery{
		Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"), ID: router.Param(r, "asset"),
		Account: values.Get("account"), Region: values.Get("region"),
	}, nil
}

func DatabaseRestoreWindowsOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	timeSchema := openapi.Schema{Type: "string", Format: "date-time"}
	window := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"start_at": timeSchema, "end_at": timeSchema,
	}}
	snapshot := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"observed_at": timeSchema,
		"scope":       openapi.String,
		"windows":     {Type: "array", Items: &window},
	}}
	return openapi.Op{OperationID: "getDatabaseRestoreWindows", Security: auth, Summary: "Read the point-in-time restore windows reported by the vendor for managed databases",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		}, Responses: map[string]openapi.Response{
			"200": {Description: "Vendor-reported UTC windows and snapshot time. instance is an instance-level window; source_instance means the target is the source instance. An empty array means the vendor reports no restorable windows.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
					Type: "object", Properties: map[string]openapi.Schema{"data": snapshot},
				}}}},
			"400": {Description: "invalid scope"},
			"401": {Description: "invalid credentials"},
			"403": {Description: "invalid project authorization"},
			"404": {Description: "asset not visible or no snapshot for the current credentials"},
			"503": {Description: "inventory storage unavailable"},
		}}
}
