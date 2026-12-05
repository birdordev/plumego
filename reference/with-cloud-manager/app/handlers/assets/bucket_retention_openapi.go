package assets

import "github.com/birdordev/plumego/x/openapi"

func BucketRetentionOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	retention := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"state": openapi.String, "period": openapi.Integer, "unit": openapi.String,
	}}
	data := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"retention": retention, "observed_at": {Type: "string", Format: "date-time"},
	}}
	return openapi.Op{
		OperationID: "readProjectBucketRetention",
		Params:      []openapi.Param{{Name: "account", In: "query", Required: true, Schema: openapi.String}},
		Security:    readAuth,
		Responses: map[string]openapi.Response{
			"200": {Description: "Observed bucket retention policy or object lock with optional default duration", Content: map[string]openapi.MediaType{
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
