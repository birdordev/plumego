package governance

import (
	"maps"

	"github.com/birdordev/plumego/x/openapi"
)

func TenantProjectsOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	project := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "role": openapi.String, "organization": openapi.String, "organization_revision": openapi.String,
	}}
	receipt := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "initial_admin": openapi.String, "created": openapi.Boolean, "organization": openapi.String,
	}}
	event := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "action": openapi.String, "subject_id": openapi.String, "principal": openapi.String,
		"actor": openapi.String, "revision": openapi.String, "active": openapi.Boolean,
		"organization": openapi.String, "organization_parent": openapi.String, "organization_name": openapi.String,
		"occurred_at": {Type: "string", Format: "date-time"},
	}}
	common := tenantAdministrationResponses()
	list := maps.Clone(common)
	list["200"] = projectAccessResponse(projectAccessPageSchema(project), "Directory of tenant projects; role is returned only when the caller also belongs to the project.")
	hints["GET "+TenantProjectsRoute] = openapi.Op{OperationID: "listTenantProjects", Security: readAuth,
		Params: projectAccessPaging(), Responses: list}
	create := maps.Clone(common)
	create["201"] = projectAccessResponse(receipt, "Project created, or the existing receipt for an identical request.")
	create["404"] = openapi.Response{Description: "The initial administrator must be an enabled person identity in the current tenant, and the specified organization must exist"}
	create["409"] = openapi.Response{Description: "Project ID already exists with different creation parameters, or the target organization is archived"}
	create["413"] = openapi.Response{Description: "Request body exceeds 1 KiB"}
	create["415"] = openapi.Response{Description: "Unsupported media type"}
	hints["POST "+TenantProjectsRoute] = openapi.Op{OperationID: "createTenantProject", Security: writeAuth, Responses: create,
		Body: projectServiceBody("id and initial_admin are both required. organization may name an enabled organization in the same tenant.", map[string]openapi.Schema{"id": openapi.String, "initial_admin": openapi.String, "organization": openapi.String})}
	audit := maps.Clone(common)
	audit["200"] = projectAccessResponse(openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &event}, "next_after": openapi.String,
	}}, "Tenant administration audit read by event sequence.")
	params := projectAccessPaging()
	params[0].Description = "next_after from the previous page"
	hints["GET "+TenantAuditRoute] = openapi.Op{OperationID: "listTenantAdministrationEvents", Security: readAuth,
		Params: params, Responses: audit}
}

func tenantAdministrationResponses() map[string]openapi.Response {
	return map[string]openapi.Response{
		"400": {Description: "Invalid request parameter"}, "401": {Description: "Missing or invalid credential"},
		"403": {Description: "Current identity is not an administrator of the tenant"}, "503": {Description: "Tenant store unavailable"},
	}
}
