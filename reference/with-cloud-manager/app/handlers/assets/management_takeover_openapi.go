package assets

import "github.com/birdordev/plumego/x/openapi"

func ManagementTakeoverOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct{ method, id, status, description string }{
		{"GET", "getAssetManagementTakeover", "200", "Read the current pending takeover or a null pending field"},
		{"POST", "requestAssetManagementTakeover", "202", "Request restoration of platform write authority as project administrator"},
		{"PATCH", "reviewAssetManagementTakeover", "200", "Approve or reject as an independent project approver. Approval applies the requested policy atomically."},
	} {
		op := operation(item.id, item.status, item.description, item.method != "GET")
		op.Params = []openapi.Param{
			{Name: "kind", In: "path", Required: true, Schema: openapi.String, Description: "instance or a kind supported by the asset management route"},
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		}
		op.Responses["400"] = openapi.Response{Description: "Invalid asset or takeover request"}
		if item.method != "GET" {
			op.Responses["409"] = openapi.Response{Description: "Conflicting request, expired review, or blocking operation"}
			op.Responses["412"] = openapi.Response{Description: "Management, ownership, credential, or membership revision changed"}
			properties := map[string]openapi.Schema{"id": openapi.String, "decision": openapi.String}
			description := "Supply id and decision (approve or reject)."
			if item.method == "POST" {
				op.Params = append(op.Params, openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String})
				properties = map[string]openapi.Schema{"mode": openapi.String, "coverage": openapi.String, "ownership_revision": openapi.String}
				description = "Supply mode and ownership_revision as a decimal string. Instance requests may also specify coverage."
			}
			op.Body = &openapi.RequestBody{Required: true, Description: description, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}},
			}}
		}
		hints[item.method+" "+ManagementTakeoverRoute] = op
	}
}
