package assets

import "github.com/birdordev/plumego/x/openapi"

func ManagementTakeoverOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	queue := operation("listPendingManagementTakeovers", "200", "List reviewable takeover requests by expiration. Administrators see their own requests and approvers see their project queue.", false)
	queue.Params = []openapi.Param{
		{Name: "account", In: "query", Schema: openapi.String},
		{Name: "region", In: "query", Schema: openapi.String},
		{Name: "kind", In: "query", Schema: openapi.String},
		{Name: "limit", In: "query", Schema: openapi.Schema{Type: "integer"}, Description: "Page size from 1 to 200. Defaults to 50."},
		{Name: "cursor", In: "query", Schema: openapi.String},
	}
	queue.Responses["400"] = openapi.Response{Description: "Invalid list filter or cursor"}
	setTakeoverReadSchema(&queue, takeoverPageSchema(takeoverItemSchema()))
	hints["GET "+ManagementTakeoverQueueRoute] = queue
	managementTakeoverHistoryOpenAPI(hints, operation, queue.Params)
	managementTakeoverAssetOpenAPI(hints, operation)
}

func takeoverItemSchema() openapi.Schema {
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "mode": openapi.String, "coverage": openapi.String, "status": openapi.String,
		"account": openapi.String, "region": openapi.String, "kind": openapi.String, "asset_id": openapi.String,
		"name": openapi.String, "requester": openapi.String, "created_at": {Type: "string", Format: "date-time"},
		"expires_at": {Type: "string", Format: "date-time"},
	}}
	return item
}

func takeoverPageSchema(item openapi.Schema) openapi.Schema {
	return openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &item}, "next": openapi.String,
	}}
}

func setTakeoverReadSchema(op *openapi.Op, data openapi.Schema) {
	response := op.Responses["200"]
	response.Content = map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
		Type: "object", Properties: map[string]openapi.Schema{"data": data},
	}}}
	op.Responses["200"] = response
}

func managementTakeoverHistoryOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op, listParams []openapi.Param) {
	item := takeoverItemSchema()
	item.Properties["reviewer"] = openapi.String
	item.Properties["reviewed_at"] = openapi.Schema{Type: "string", Format: "date-time"}
	history := operation("listManagementTakeoverHistory", "200", "List approved, rejected, expired, and stale project takeovers by request time, newest first", false)
	history.Params = append(listParams, openapi.Param{Name: "status", In: "query", Schema: openapi.String,
		Description: "Filter by approved, rejected, expired, or stale."})
	history.Responses["400"] = openapi.Response{Description: "Invalid list filter or cursor"}
	setTakeoverReadSchema(&history, takeoverPageSchema(item))
	hints["GET "+ManagementTakeoverHistoryRoute] = history
	record := operation("getManagementTakeoverRecord", "200", "Read a takeover by request ID using application-time metadata and its effective state", false)
	setTakeoverReadSchema(&record, item)
	hints["GET "+ManagementTakeoverRecordRoute] = record
}

func managementTakeoverAssetOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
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
