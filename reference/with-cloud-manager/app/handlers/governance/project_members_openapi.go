package governance

import (
	"maps"

	"github.com/birdordev/plumego/x/openapi"
)

func projectMemberSchema() openapi.Schema {
	return openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"principal": openapi.String, "kind": openapi.String, "principal_active": openapi.Boolean,
		"role": openapi.String, "active": openapi.Boolean, "revision": openapi.String,
	}}
}

func projectAccessPageSchema(item openapi.Schema) openapi.Schema {
	return openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &item}, "next": openapi.String,
	}}
}

func projectAccessResponse(schema openapi.Schema, description string) openapi.Response {
	return openapi.Response{Description: description, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": schema}}},
	}}
}

func projectAccessPaging() []openapi.Param {
	return []openapi.Param{
		{Name: "after", In: "query", Schema: openapi.String, Description: "next from the previous page"},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "1 to 100, default 50"},
	}
}

func ProjectMembersOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	member := projectMemberSchema()
	page := projectAccessPageSchema(member)
	common := map[string]openapi.Response{
		"400": {Description: "Invalid request parameter"}, "401": {Description: "Missing or invalid credential"},
		"403": {Description: "Current identity is not an administrator of the project"}, "503": {Description: "Member store unavailable"},
	}
	list := maps.Clone(common)
	list["200"] = projectAccessResponse(page, "Project member list including disabled members and the next-page position.")
	hints["GET "+ProjectMembersRoute] = openapi.Op{OperationID: "listProjectMembers", Security: readAuth, Responses: list,
		Params: projectAccessPaging()}
	read := maps.Clone(common)
	read["200"] = projectAccessResponse(member, "Project member and the current revision ETag.")
	read["404"] = openapi.Response{Description: "Member not found"}
	hints["GET "+ProjectMemberRoute] = openapi.Op{OperationID: "getProjectMember", Security: readAuth, Responses: read}
	write := maps.Clone(read)
	write["404"] = openapi.Response{Description: "The same-tenant identity or the project member to disable does not exist"}
	write["409"] = openapi.Response{Description: "Cannot enable a disabled identity or revoke the last administrator"}
	write["412"] = openapi.Response{Description: "Missing If-Match or member revision mismatch"}
	write["413"] = openapi.Response{Description: "Request body exceeds 1 KiB"}
	write["415"] = openapi.Response{Description: "Unsupported media type"}
	hints["PUT "+ProjectMemberRoute] = openapi.Op{OperationID: "setProjectMember", Security: writeAuth, Responses: write,
		Params: []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String,
			Description: "New members use the quoted 0; existing members use the current ETag."}},
		Body: &openapi.RequestBody{Required: true, Description: "role and active are both required. role allows viewer, operator, approver or admin.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
				Type: "object", Properties: map[string]openapi.Schema{"role": openapi.String, "active": openapi.Boolean},
			}}},
		}}
}
