package assets

import (
	"net/http"

	"github.com/birdordev/plumego/x/openapi"
)

func InstanceDesiredPowerOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	schema := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"data": {Type: "object", Properties: map[string]openapi.Schema{
			"ownership_revision": openapi.String, "assessment": openapi.String,
			"desired": {Type: "object", Properties: map[string]openapi.Schema{
				"state": openapi.String, "max_age_seconds": openapi.Integer, "revision": openapi.String,
				"modified_at": {Type: "string", Format: "date-time"},
			}},
			"observed": {Type: "object", Properties: map[string]openapi.Schema{
				"provider": openapi.String, "provider_status": openapi.String, "source": openapi.String,
				"state": openapi.String, "availability": openapi.String, "observed_at": {Type: "string", Format: "date-time"},
			}},
		}},
	}}
	for _, item := range []struct{ method, id, description string }{
		{"GET", "getInstanceDesiredPower", "Read an instance power expectation and its latest observation assessment."},
		{"PUT", "setInstanceDesiredPower", "Version and audit an instance power expectation for later comparison."},
	} {
		write := item.method == "PUT"
		op := operation(item.id, "200", item.description, write)
		op.Params = []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		}
		response := op.Responses["200"]
		response.Content = map[string]openapi.MediaType{"application/json": {Schema: schema}}
		op.Responses["200"] = response
		op.Responses["400"] = openapi.Response{Description: "Invalid asset reference or power expectation."}
		if write {
			op.Responses["412"] = openapi.Response{Description: "The expectation or asset ownership revision changed."}
			op.Params = append(op.Params, openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String,
				Description: "Quoted expectation revision. An unconfigured asset starts at zero."})
			op.Body = &openapi.RequestBody{Required: true, Description: "State is running, stopped, or unset. max_age_seconds is 60 to 604800. Supply the current ownership_revision as a decimal string.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"state": openapi.String, "max_age_seconds": openapi.Integer, "ownership_revision": openapi.String,
				}}}}}
		}
		hints[item.method+" "+InstanceDesiredPowerRoute] = op
	}
}

func InstancePowerDriftOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	op := operation("listInstancePowerDrift", "200", "Project-owned instances with fresh observations that differ from their power expectations.", false)
	op.Params = []openapi.Param{
		{Name: "account", In: "query", Schema: openapi.String},
		{Name: "region", In: "query", Schema: openapi.String},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "Page size from 1 to 200. Defaults to 50."},
		{Name: "cursor", In: "query", Schema: openapi.String, Description: "Continuation cursor from the same project's query with the same filters."},
	}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "account": openapi.String, "region": openapi.String, "provider": openapi.String,
		"desired_state": openapi.String, "observed_state": openapi.String, "source": openapi.String,
		"observed_at": {Type: "string", Format: "date-time"},
	}}
	schema := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"data": {Type: "object", Properties: map[string]openapi.Schema{
			"items": {Type: "array", Items: &item},
			"next":  openapi.String,
		}},
	}}
	response := op.Responses["200"]
	response.Content = map[string]openapi.MediaType{"application/json": {Schema: schema}}
	op.Responses["200"] = response
	op.Responses["400"] = openapi.Response{Description: "Invalid query filter, page size, or continuation cursor."}
	hints[http.MethodGet+" "+InstancePowerDriftRoute] = op
}
