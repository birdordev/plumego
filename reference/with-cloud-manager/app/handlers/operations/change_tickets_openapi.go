package operationhttp

import (
	"github.com/birdordev/plumego/x/openapi"
)

func ChangeTicketOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	responses := func(status, description string, hasBody bool) map[string]openapi.Response {
		result := map[string]openapi.Response{
			status: {Description: description},
			"400":  {Description: "invalid ticket request or query parameters"},
			"401":  {Description: "credentials missing, expired, or invalid"},
			"403":  {Description: "insufficient project or ticket permission"},
			"503":  {Description: "ticket storage unavailable"},
		}
		if hasBody {
			result["413"] = openapi.Response{Description: "body exceeds the size limit"}
			result["415"] = openapi.Response{Description: "invalid media type"}
		} else {
			result["404"] = openapi.Response{Description: "no requested ticket policy for the project or operation"}
		}
		return result
	}
	policyBody := &openapi.RequestBody{Required: true, Description: "actions is the exact action list. A standalone * covers all operations; updating to an empty array disables it. verifier is a service principal with view-only permission in the project.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"actions": {Type: "array", Items: &openapi.String}, "verifier": openapi.String}}}}}
	get := openapi.Op{OperationID: "getProjectChangeTicketPolicy", Security: readAuth,
		Params:    []openapi.Param{{Name: "revision", In: "query", Schema: openapi.Integer}},
		Responses: responses("200", "Project administrators read the policy revision and strong ETag", false)}
	create := openapi.Op{OperationID: "createProjectChangeTicketPolicy", Security: writeAuth, Body: policyBody,
		Responses: responses("201", "Project administrators publish the first ticket policy", true)}
	create.Responses["409"] = openapi.Response{Description: "ticket policy already exists"}
	update := openapi.Op{OperationID: "updateProjectChangeTicketPolicy", Security: writeAuth, Body: policyBody,
		Params:    []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}},
		Responses: responses("200", "Publish a new policy revision; already accepted operations keep the previous revision", true)}
	update.Responses["412"] = openapi.Response{Description: "current strong ETag for the policy required"}
	hints["GET "+TicketPolicyRoute], hints["POST "+TicketPolicyRoute], hints["PUT "+TicketPolicyRoute] = get, create, update

	ticketTimestamp := openapi.Schema{Type: "string", Format: "date-time"}
	dispatchApproval := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"stage": openapi.String, "source_revision": openapi.String, "authorized_at": ticketTimestamp, "valid_until": ticketTimestamp,
	}}
	ticket := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"policy_revision": openapi.String, "ready": openapi.Boolean,
		"evidence": {Type: "object", Properties: map[string]openapi.Schema{
			"ticket_id": openapi.String, "source_revision": openapi.String, "decision": openapi.String,
			"recorded_at": ticketTimestamp, "valid_until": ticketTimestamp,
		}},
		"dispatch_approvals": {Type: "array", Items: &dispatchApproval},
	}}
	ticketContent := map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
		Properties: map[string]openapi.Schema{"data": ticket}}}}
	ticketRead := responses("200", "Returns the pinned policy, current external receipt and exact approvals checked at dispatch or replay", false)
	ticketRead["200"] = openapi.Response{Description: ticketRead["200"].Description, Content: ticketContent}
	hints["GET "+ChangeTicketRoute] = openapi.Op{OperationID: "getOperationChangeTicket", Security: readAuth, Responses: ticketRead}
	receipt := openapi.Op{OperationID: "recordOperationChangeTicket", Security: []openapi.SecurityRequirement{{"serviceBearer": {}}},
		Body: &openapi.RequestBody{Required: true, Description: "The service principal specified by the policy reports a ticket approval or withdrawal. source_revision is a monotonically increasing decimal string; approved requires a valid_until within 24 hours, and revoked omits valid_until.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
				Properties: map[string]openapi.Schema{"ticket_id": openapi.String, "source_revision": openapi.String,
					"decision": openapi.String, "valid_until": {Type: "string", Format: "date-time"}}}}}},
		Responses: responses("200", "Persists ticket evidence; an identical current receipt replays safely", true)}
	receipt.Responses["200"] = openapi.Response{Description: receipt.Responses["200"].Description, Content: ticketContent}
	receipt.Responses["409"] = openapi.Response{Description: "ticket binding, revision, or operation state conflict"}
	hints["POST "+ChangeTicketRoute] = receipt
}
