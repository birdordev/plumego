package governance

import (
	"maps"

	"github.com/birdordev/plumego/x/openapi"
)

func ProjectServiceAccountsOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	dateTime := openapi.Schema{Type: "string", Format: "date-time"}
	credential := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": {Type: "string", Format: "uuid"}, "created_at": dateTime,
		"expires_at": dateTime, "revoked_at": dateTime, "status": openapi.String,
	}}
	common := map[string]openapi.Response{
		"400": {Description: "Invalid request parameter"}, "401": {Description: "Missing or invalid credential"},
		"403": {Description: "Current identity is not an administrator of the project"}, "503": {Description: "Project identity store unavailable"},
	}
	with := func(code string, response openapi.Response) map[string]openapi.Response {
		values := maps.Clone(common)
		values[code] = response
		return values
	}
	member := projectMemberSchema()
	hints["GET "+ProjectServiceAccountsRoute] = openapi.Op{OperationID: "listProjectServiceAccounts", Security: readAuth, Params: projectAccessPaging(),
		Responses: with("200", projectAccessResponse(projectAccessPageSchema(member), "Service accounts managed by the current project and the next-page position."))}
	list := with("200", projectAccessResponse(projectAccessPageSchema(credential), "Credential metadata and the next-page position."))
	missing := openapi.Response{Description: "No such service account or credential in the current project"}
	list["404"] = missing
	hints["GET "+ProjectCredentialsRoute] = openapi.Op{OperationID: "listProjectServiceCredentials", Security: readAuth,
		Params: projectAccessPaging(), Responses: list}
	create := with("201", projectAccessResponse(member, "Service account and its project member record created."))
	issue := with("201", projectAccessResponse(credential, "Credential ID, expiry and status."))
	for _, result := range []map[string]openapi.Response{create, issue} {
		result["409"] = openapi.Response{Description: "Identity or credential already exists, or the current state does not allow issue or rotation"}
		result["413"] = openapi.Response{Description: "Request body exceeds 1 KiB"}
		result["415"] = openapi.Response{Description: "Unsupported media type"}
	}
	issue["404"] = missing
	hints["POST "+ProjectServiceAccountsRoute] = openapi.Op{OperationID: "createProjectServiceAccount", Security: writeAuth, Responses: create,
		Body: projectServiceBody("principal and role are both required.", map[string]openapi.Schema{"principal": openapi.String, "role": openapi.String})}
	hints["POST "+ProjectCredentialsRoute] = openapi.Op{OperationID: "issueProjectServiceCredential", Security: writeAuth, Responses: issue,
		Body: projectServiceBody("sha256 and ttl_seconds are both required. Use replaces to name an active credential ID in the same account to revoke atomically.",
			map[string]openapi.Schema{"sha256": openapi.String, "ttl_seconds": openapi.Integer, "replaces": {Type: "string", Format: "uuid"}})}
	revoke := with("200", projectAccessResponse(credential, "Credential revoked; revoking again returns the same result."))
	revoke["404"] = missing
	revoke["409"] = openapi.Response{Description: "Revoking would leave the project without an active administrator credential"}
	hints["DELETE "+ProjectCredentialRoute] = openapi.Op{OperationID: "revokeProjectServiceCredential", Security: writeAuth, Responses: revoke}
}

func projectServiceBody(description string, schema map[string]openapi.Schema) *openapi.RequestBody {
	return &openapi.RequestBody{Required: true, Description: description, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: schema}},
	}}
}
