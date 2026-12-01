package governance

import (
	"net/http"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/assets"
	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/inventory"
)

const IdleResourcesRoute = transport.GovernanceRoute + "/idle-resources"

func IdleResourcesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return assets.ServeInventory(func(r *http.Request) (inventory.Query, error) {
		query, state, err := parseGovernanceReportQuery(r, true)
		if err == nil && state != "" {
			err = inventory.ErrInvalidQuery
		}
		return query, err
	}, store.IdleResources, func(w http.ResponseWriter, r *http.Request, page inventory.IdleResources) error {
		return contract.WriteResponse(w, r, http.StatusOK, page, nil)
	}, logger)
}

func IdleResourcesOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "provider": openapi.String, "region": openapi.String, "kind": openapi.String,
		"id": openapi.String, "name": openapi.String, "size_gib": openapi.Integer,
		"observed_at": stamp, "completed_at": stamp,
	}}
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &item}, "next": openapi.String,
	}}
	return openapi.Op{OperationID: "listIdleResources", Security: readAuth,
		Params: []openapi.Param{
			{Name: "account", In: "query", Schema: openapi.String},
			{Name: "region", In: "query", Schema: openapi.String},
			{Name: "kind", In: "query", Schema: openapi.String, Description: "volume or elastic-ip"},
			{Name: "cursor", In: "query", Schema: openapi.String},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "1 to 200, default 50."},
		}, Responses: map[string]openapi.Response{
			"200": {Description: "Detached data volumes and unbound IPv4 elastic IPs from fresh completed inventory for the current credentials.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}}}},
			"400": {Description: "invalid filters or cursor"}, "401": {Description: "missing or invalid credentials"},
			"403": {Description: "insufficient project permission"}, "503": {Description: "inventory storage unavailable"},
		}}
}
