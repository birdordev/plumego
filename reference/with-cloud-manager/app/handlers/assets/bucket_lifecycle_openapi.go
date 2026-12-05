package assets

import "github.com/birdordev/plumego/x/openapi"

func BucketLifecycleOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	summary := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"status": openapi.String, "enabled_rules": openapi.Integer, "disabled_rules": openapi.Integer,
		"current_expiration_rules": openapi.Integer, "previous_expiration_rules": openapi.Integer, "delete_marker_rules": openapi.Integer,
		"transition_rules": openapi.Integer, "multipart_cleanup_rules": openapi.Integer,
	}}
	data := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"summary": summary, "observed_at": {Type: "string", Format: "date-time"},
	}}
	return openapi.Op{
		OperationID: "readProjectBucketLifecycle",
		Params:      []openapi.Param{{Name: "account", In: "query", Required: true, Schema: openapi.String}},
		Security:    readAuth,
		Responses: map[string]openapi.Response{
			"200": {Description: "Observed lifecycle rule counts by status and action type", Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": data}}},
			}},
			"400": {Description: "Invalid object bucket identifier or account parameter"},
			"401": {Description: "Invalid service credential"},
			"403": {Description: "Project not accessible"},
			"404": {Description: "Object bucket not visible or without valid observation"},
			"503": {Description: "Store unavailable"},
		},
	}
}
