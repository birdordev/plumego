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
	op.Summary = "Request database recovery from a point in time or an eligible backup"
	op.Responses = maps.Clone(submit.Responses)
	op.Responses["202"] = openapi.Response{Description: "Recovery is requested and requires independent approval"}
	op.Responses["412"] = openapi.Response{Description: "source asset ownership, the specified snapshot, or the isolated target topology is invalid"}
	properties := make(map[string]openapi.Schema)
	for _, key := range []string{"account", "region", "source_id", "destination_id", "destination_region", "name", "vpc_id", "subnet_id", "security_group_id", "zone", "flavor", "storage_type"} {
		properties[key] = openapi.String
	}
	properties["observed_at"] = openapi.Schema{Type: "string", Format: "date-time"}
	properties["restore_time"] = properties["observed_at"]
	properties["backup_id"] = openapi.String
	properties["backup_file_id"] = openapi.String
	properties["engine"] = openapi.String
	properties["database_names"] = openapi.Schema{Type: "array", Items: &openapi.String}
	for _, key := range []string{"destination_revision", "storage_gib", "cpu", "memory_mib"} {
		properties[key] = openapi.Integer
	}
	op.Body = &openapi.RequestBody{Required: true,
		Description: "If-Match uses the source instance ownership revision. Supply exactly one of restore_time and backup_id and the matching snapshot observed_at. Engine defaults to mysql. For Tencent SQL Server supply destination_id and destination_revision with either a packaged backup or a point in the source restore window. Its destination is an existing empty instance in the same project and account, in a separate VPC allowlisted by the Worker. Omit the name and placement fields for this mode. " +
			"Omit destination_region for same-region restore. Supply a different destination_region for an eligible packaged backup or database-file group with a completed replica there, or for a point in the source snapshot with a matching live target window. Regional point-in-time restore requires the source cross-region backup strategy to cover the target region. The Worker must allowlist the source region for that destination. " +
			"Only Tencent SQL Server accepts database_names. Supply 1 to 32 unique exact database names for selective recovery, or omit the field to restore the full set. An empty array or null is invalid. " +
			"For a Tencent SQL Server single-database backup file, use the projected group-* value as backup_id, its exact positive decimal file ID as backup_file_id (string), and exactly one database name. The Worker verifies that the file belongs to the selected source, group, region, and database, and checks the exact file replica when restoring across regions. " +
			"Other supported engines create a new instance using the Worker placement. The new-instance mode requires security_group_id on Tencent Cloud and Huawei Cloud and cpu and memory_mib on Tencent Cloud. Restore_time is RFC 3339 with timezone, at most millisecond precision for Huawei Cloud and second precision for Tencent Cloud and Alibaba Cloud.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}}}}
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
			"200": {Description: "Vendor-reported UTC windows and snapshot time. instance is a general instance-level window; source_instance reports the source instance window and requires a separate live check for the selected destination. An empty array means the vendor reports no restorable windows.",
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
