package accounts

import "github.com/birdordev/plumego/x/openapi"

func InventoryEventsOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	receipt := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"schedule_id": openapi.String, "accepted_at": {Type: "string", Format: "date-time"}, "duplicate": openapi.Boolean,
	}}
	submit := operation("submitInventoryEvent", "202", "Schedule an account inventory refresh and return its durable receipt", true)
	submit.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	submit.Responses["202"] = eventResponse(submit.Responses["202"], receipt)
	submit.Responses["409"] = openapi.Response{Description: "The account or schedule cannot run, or the event ID already refers to a different scope."}
	submit.Body = scheduleBody("The bridge must supply a stable event ID, the exact inventory region and the resource kind. Only enabled discovery schedules can be triggered.", map[string]openapi.Schema{
		"id": openapi.String, "region": openapi.String, "kind": openapi.String,
	})
	hints["POST "+AccountInventoryEventsRoute] = submit

	native := operation("submitNativeInventoryEvent", "202", "Accept an authenticated cloud function notification for instance inventory", true)
	native.Security = submit.Security
	native.Responses["202"] = eventResponse(native.Responses["202"], receipt)
	native.Responses["403"] = openapi.Response{Description: "Source grant is missing or the notification does not match the verified account or region."}
	native.Body = scheduleBody("The function supplies the verified remote identity and resource region along with one native notification object.",
		map[string]openapi.Schema{"remote_identity": openapi.String, "region": openapi.String, "event": {Type: "object"}})
	hints["POST "+AccountNativeInventoryEventsRoute] = native
	hints["POST "+AccountRedfishInventoryEventsRoute] = redfishInventoryEventOpenAPI(operation, submit.Security)
	hints["GET "+RedfishDeliveryEvidenceRoute] = redfishDeliveryEvidenceOpenAPI(operation)

	source := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"principal": openapi.String, "active": openapi.Boolean, "revision": openapi.String,
	}}
	list := operation("listInventoryEventSources", "200", "List service identities granted control of this account's inventory events", false)
	list.Params = []openapi.Param{
		{Name: "after", In: "query", Schema: openapi.String, Description: "next returned by the previous page"},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100"},
	}
	list.Responses["200"] = eventResponse(list.Responses["200"], openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &source}, "next": openapi.String,
	}})
	list.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters."}
	hints["GET "+AccountInventoryEventSourcesRoute] = list

	get := operation("getInventoryEventSource", "200", "Current source grant and ETag", false)
	get.Responses["200"] = eventResponse(get.Responses["200"], source)
	get.Responses["400"] = openapi.Response{Description: "Invalid source identifier or query parameters."}
	hints["GET "+AccountInventoryEventSourceRoute] = get

	set := operation("setInventoryEventSource", "200", "Grant or revoke an account-specific inventory event source", true)
	set.Responses["200"] = eventResponse(set.Responses["200"], source)
	set.Responses["412"] = openapi.Response{Description: "Current source grant ETag required."}
	set.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String,
		Description: "Use the current quoted revision, or \"0\" to grant access for the first time."}}
	set.Body = scheduleBody("The active field is required. The target must be an active project service identity when granting access.",
		map[string]openapi.Schema{"active": openapi.Boolean})
	hints["PUT "+AccountInventoryEventSourceRoute] = set
}

func redfishInventoryEventOpenAPI(operation func(string, string, string, bool) openapi.Op, security []openapi.SecurityRequirement) openapi.Op {
	op := operation("submitRedfishInventoryEvents", "202", "Accept a Redfish Event delivery and expedite the account's bare-metal inventory", true)
	op.Security = security
	op.Responses["202"] = eventResponse(op.Responses["202"], openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"schedule_id": openapi.String, "accepted": openapi.Integer, "duplicates": openapi.Integer, "ignored": openapi.Integer,
	}})
	op.Responses["403"] = openapi.Response{Description: "The service identity lacks an event-source grant or the subscription Context does not match the verified Redfish identity."}
	op.Responses["409"] = openapi.Response{Description: "The account or bare-metal plan cannot run."}
	op.Responses["413"] = openapi.Response{Description: "Event delivery exceeds 1 MiB."}
	op.Body = scheduleBody("Redfish Event delivery with the verified account identity in each Context, or in the legacy delivery Context. Entries for Systems and Chassis advance the existing discovery plan.",
		map[string]openapi.Schema{"@odata.type": openapi.String, "Context": openapi.String,
			"Events": {Type: "array", Items: &openapi.Schema{Type: "object"}}})
	return op
}

func eventResponse(response openapi.Response, schema openapi.Schema) openapi.Response {
	response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
		Type: "object", Properties: map[string]openapi.Schema{"data": schema},
	}}}
	return response
}
