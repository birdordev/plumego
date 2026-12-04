package accounts

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
)

const PreflightBindingsPath = "cloud-account-preflight-bindings"
const PreflightBindingsRoute = "/v1/tenants/:tenant/projects/:project/" + PreflightBindingsPath
const PreflightBindingsResponseLimit = 32 << 10

func PreflightBindingsHandler(admin identity.AccountAdmin, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		requested, err := preflightBindingQuery(r.URL.RawQuery)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		evidence, err := admin.ReadAccountBindingEvidence(ctx, token, scope, requested)
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, evidence, nil); err != nil {
			logger.Warn("project preflight binding response write failed", plumelog.Fields{})
		}
	})
}

func preflightBindingQuery(raw string) ([]string, error) {
	if len(raw) > 16<<10 {
		return nil, identity.ErrAccountInvalid
	}
	query, err := url.ParseQuery(raw)
	requested := query["account"]
	if err != nil || len(query) != 1 || len(requested) == 0 || len(requested) > identity.CloudAccountBindingLimit {
		return nil, identity.ErrAccountInvalid
	}
	seen := make(map[string]bool, len(requested))
	for _, account := range requested {
		if account == "" || seen[account] {
			return nil, identity.ErrAccountInvalid
		}
		seen[account] = true
	}
	return requested, nil
}

func PreflightBindingsOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	account := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "provider": openapi.String, "mode": openapi.String,
		"owned":               openapi.Boolean,
		"credential_revision": openapi.String, "binding_fingerprint": openapi.String,
	}}
	evidence := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"tenant": openapi.String, "project": openapi.String, "as_of": {Type: "string", Format: "date-time"},
		"accounts": {Type: "array", Items: &account},
		"recovery": {Type: "object", Properties: map[string]openapi.Schema{
			"generation": openapi.String, "frozen": openapi.Boolean, "thawed_at": {Type: "string", Format: "date-time"},
		}},
	}}
	return openapi.Op{OperationID: "getProjectCloudAccountPreflightBindings", Security: auth,
		Params: []openapi.Param{{Name: "account", In: "query", Required: true,
			Description: "Repeat account for each of 1 to 64 distinct, approved cloud account IDs.",
			Schema:      openapi.Schema{Type: "array", Items: &openapi.String}}},
		Responses: map[string]openapi.Response{
			"200": {Description: "Authorized fingerprints and credential revisions from one PostgreSQL primary snapshot.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": evidence}}}}},
			"400": {Description: "Invalid account query"}, "401": {Description: "Missing or invalid credentials"},
			"403": {Description: "One or more accounts are inaccessible or unverified"},
			"503": {Description: "Primary database snapshot unavailable"},
		},
	}
}
