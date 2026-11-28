package governance

import (
	"github.com/birdordev/plumego/x/openapi"
)

func TagPolicyOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	responses := func(status, description string) map[string]openapi.Response {
		return map[string]openapi.Response{
			status: {Description: description},
			"400":  {Description: "invalid rules or query parameters"},
			"401":  {Description: "credentials missing, expired, or invalid"},
			"403":  {Description: "insufficient project permission"},
			"503":  {Description: "tag governance storage unavailable"},
		}
	}
	latest := openapi.Op{OperationID: "getProjectTagPolicy", Security: readAuth,
		Params:    []openapi.Param{{Name: "revision", In: "query", Schema: openapi.Integer, Description: "omit to read the current rules"}},
		Responses: responses("200", "Rules are stored by revision; the ETag is the revision read")}
	latest.Responses["404"] = openapi.Response{Description: "no rules for the project or the specified historical revision"}
	hints["GET "+TagPolicyRoute] = latest

	rule := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"kind": openapi.String, "required_keys": {Type: "array", Items: &openapi.String},
	}}
	body := &openapi.RequestBody{Required: true, Description: "rules and max_age_seconds are required. At most one rule per asset type; each rule contains kind and required_keys. An empty rules array disables evaluation. Evidence validity is 60 to 604800 seconds. alert_on_noncompliance is optional: when omitted on first creation it is disabled, and when omitted on update the previous version is kept.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{
				"rules": {Type: "array", Items: &rule}, "max_age_seconds": openapi.Integer,
				"alert_on_noncompliance": {Type: "boolean"},
			}}}}}
	create := openapi.Op{OperationID: "createProjectTagPolicy", Security: writeAuth, Body: body,
		Responses: responses("201", "Project administrators publish the first revision of the rules and the ETag")}
	create.Responses["409"] = openapi.Response{Description: "rules already exist"}
	update := openapi.Op{OperationID: "updateProjectTagPolicy", Security: writeAuth, Body: body,
		Params:    []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}},
		Responses: responses("200", "Project administrators publish a new revision and the ETag")}
	update.Responses["412"] = openapi.Response{Description: "current strong ETag for the rules required"}
	for _, entry := range []map[string]openapi.Response{create.Responses, update.Responses} {
		entry["413"] = openapi.Response{Description: "body exceeds the size limit"}
		entry["415"] = openapi.Response{Description: "invalid media type"}
	}
	hints["POST "+TagPolicyRoute], hints["PUT "+TagPolicyRoute] = create, update

	report := openapi.Op{OperationID: "listProjectTagCompliance", Security: readAuth,
		Params: []openapi.Param{
			{Name: "kind", In: "query", Required: true, Schema: openapi.String},
			{Name: "state", In: "query", Schema: openapi.String, Description: "compliant, noncompliant, or unknown"},
			{Name: "account", In: "query", Schema: openapi.String},
			{Name: "region", In: "query", Schema: openapi.String},
			{Name: "cursor", In: "query", Schema: openapi.String},
			{Name: "limit", In: "query", Schema: openapi.Integer},
		}, Responses: responses("200", "Returns the current rule revision, asset compliance state, evidence time, missing keys, and the pagination cursor")}
	report.Responses["404"] = openapi.Response{Description: "the current rules do not cover this asset type"}
	hints["GET "+TagComplianceRoute] = report
}
