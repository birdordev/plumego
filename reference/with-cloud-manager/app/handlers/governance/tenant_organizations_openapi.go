package governance

import (
	"maps"

	"github.com/birdordev/plumego/x/openapi"
)

func TenantOrganizationsOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	fields := map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "parent": openapi.String,
		"active": openapi.Boolean, "revision": openapi.String,
	}
	unit := openapi.Schema{Type: "object", Properties: fields}
	assign := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "organization": openapi.String, "organization_revision": openapi.String,
	}}

	list := tenantAdministrationResponses()
	list["200"] = projectAccessResponse(projectAccessPageSchema(unit), "Organizations in the tenant, including archived units.")
	hints["GET "+TenantOrganizationsRoute] = openapi.Op{OperationID: "listTenantOrganizations", Security: readAuth,
		Params: projectAccessPaging(), Responses: list}
	organizationRecordOpenAPI(hints, TenantOrganizationRoute, "TenantOrganization", unit,
		projectServiceBody("Name and active are required. An omitted or empty parent places the unit at the root.", map[string]openapi.Schema{
			"name": openapi.String, "parent": openapi.String, "active": openapi.Boolean,
		}), readAuth, writeAuth)
	organizationRecordOpenAPI(hints, TenantProjectOrganizationRoute, "TenantProjectOrganization", assign,
		projectServiceBody("Organization is required. An empty string removes the assignment.", map[string]openapi.Schema{
			"organization": openapi.String,
		}), readAuth, writeAuth)
}

func organizationRecordOpenAPI(hints map[string]openapi.Op, route, operation string, schema openapi.Schema, input *openapi.RequestBody, readAuth, writeAuth []openapi.SecurityRequirement) {
	read := tenantAdministrationResponses()
	read["200"] = projectAccessResponse(schema, "Current record and its ETag.")
	read["404"] = openapi.Response{Description: "The organization or project was not found in the tenant."}
	hints["GET "+route] = openapi.Op{OperationID: "get" + operation, Security: readAuth, Responses: read}

	write := maps.Clone(read)
	write["409"] = openapi.Response{Description: "Hierarchy, archive, or assignment conflicts with current state."}
	write["412"] = openapi.Response{Description: "The current ETag is required."}
	write["413"] = openapi.Response{Description: "Request body exceeds the limit."}
	write["415"] = openapi.Response{Description: "Unsupported media type."}
	hints["PUT "+route] = openapi.Op{OperationID: "set" + operation, Security: writeAuth, Body: input, Responses: write,
		Params: []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String,
			Description: "Current quoted revision. Use \"0\" for a new organization or an unassigned legacy project."}}}
}

