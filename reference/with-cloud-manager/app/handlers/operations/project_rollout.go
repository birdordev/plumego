package operationhttp

import (
	"context"
	"net/http"

	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

const ProjectRolloutPath = "operation-rollout"
const ProjectRolloutRoute = "/v1/tenants/:tenant/projects/:project/" + ProjectRolloutPath
const ProjectRolloutResponseLimit = 2 << 20

func ProjectRolloutHandler(store operations.Store, logger plumelog.StructuredLogger) http.Handler {
	return serveOperationQuery(func(query string) (struct{}, error) {
		if query != "" {
			return struct{}{}, operations.ErrInvalidQuery
		}
		return struct{}{}, nil
	}, func(ctx context.Context, token string, scope identity.Scope, _ struct{}) (operations.ProjectRolloutSnapshot, error) {
		return store.ProjectRollout(ctx, token, scope)
	}, logger)
}

func ProjectRolloutOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	rule := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"region": openapi.String, "action": openapi.String,
		"copy_direction": openapi.String, "peer_account": openapi.String, "peer_region": openapi.String}}
	account := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "provider": openapi.String, "shared": openapi.Boolean, "revision": openapi.String,
		"credential_revision": openapi.String,
		"binding_fingerprint": openapi.String,
		"rules":               {Type: "array", Items: &rule},
	}}
	snapshot := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"tenant": openapi.String, "project": openapi.String, "as_of": {Type: "string", Format: "date-time"},
		"accounts": {Type: "array", Items: &account}, "thaw_proof_sha256": openapi.String,
		"recovery_frozen_at": {Type: "string", Format: "date-time"},
		"recovery_cutoff_at": {Type: "string", Format: "date-time"},
		"recovery": {Type: "object", Properties: map[string]openapi.Schema{
			"generation": openapi.String, "frozen": openapi.Boolean, "thawed_at": {Type: "string", Format: "date-time"},
		}},
	}}
	return openapi.Op{OperationID: "getProjectOperationRollout", Security: auth, Responses: map[string]openapi.Response{
		"200": {Description: "Current rollout policies for writable Tencent Cloud, Alibaba Cloud, and Huawei Cloud accounts available to this project. Revision zero means unrestricted by rollout. A positive revision with no rules means frozen.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": snapshot}}}}},
		"400": {Description: "Unexpected query parameters"}, "401": {Description: "Credentials missing or invalid"},
		"403": {Description: "Project not accessible"}, "422": {Description: "Project rollout snapshot exceeds its limits"},
		"503": {Description: "Operation ledger unavailable or connected to a PostgreSQL standby"},
	}}
}
