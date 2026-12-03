package accounts

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const TagAssignmentRoute = AccountsRoute + "/:account/tag-assignment"
const TagAssignmentInputLimit = 256 << 10

func TagAssignmentHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		if r.URL.RawQuery != "" {
			transport.WriteAccountError(w, r, identity.ErrAccountInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		scope := inventory.TagPolicyScope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		account := router.Param(r, "account")
		var policy inventory.TagAssignmentPolicy
		var err error
		if r.Method == http.MethodPut {
			policy, err = replaceTagAssignmentRequest(ctx, store, scope, account, token, r)
		} else {
			policy, err = store.GetTagAssignmentPolicy(ctx, token, scope, account)
		}
		if err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(policy.Revision, 10)))
		if err := contract.WriteResponse(w, r, http.StatusOK, policy, nil); err != nil {
			logger.Warn("tag assignment response write failed", plumelog.Fields{})
		}
	})
}

func replaceTagAssignmentRequest(ctx context.Context, store inventory.Store, scope inventory.TagPolicyScope, account,
	token string, r *http.Request,
) (inventory.TagAssignmentPolicy, error) {
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return inventory.TagAssignmentPolicy{}, identity.ErrAccountStale
	}
	var input inventory.TagAssignmentInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: TagAssignmentInputLimit}); err != nil {
		return inventory.TagAssignmentPolicy{}, err
	}
	return store.ReplaceTagAssignmentPolicy(ctx, token, scope, account, revision, input)
}

func TagAssignmentOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	rule := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"key": openapi.String, "value": openapi.String, "target_project": openapi.String,
	}}
	rules := openapi.Schema{Type: "array", Items: &rule}
	binding := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"remote_project": openapi.String, "target_project": openapi.String,
	}}
	bindings := openapi.Schema{Type: "array", Items: &binding}
	policy := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account_revision": openapi.String, "revision": openapi.String, "rules": rules,
		"remote_project_kind": openapi.String, "remote_project_bindings": bindings,
	}}
	response := map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": policy}}}}
	read := operation("getCloudAccountTagAssignment", "200", "Read asset tag rules, remote project bindings, and current revisions for an owned account.", false)
	read.Responses["200"] = openapi.Response{Description: read.Responses["200"].Description, Content: response}
	read.Responses["400"] = openapi.Response{Description: "Unexpected query parameter or invalid account"}
	hints["GET "+TagAssignmentRoute] = read
	write := operation("replaceCloudAccountTagAssignment", "200", "Replace asset tag rules and optionally replace remote project bindings for subsequent inventory pages.", true)
	write.Responses["200"] = openapi.Response{Description: write.Responses["200"].Description, Content: response}
	write.Responses["412"] = openapi.Response{Description: "Rule set ETag or account revision is stale"}
	write.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	write.Body = &openapi.RequestBody{Required: true, Description: "Submit the current account revision and up to 128 tag rules. Omit remote project bindings to preserve them or submit up to 128 distinct bindings.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"account_revision": openapi.String, "rules": rules, "remote_project_bindings": bindings},
		}}}}
	hints["PUT "+TagAssignmentRoute] = write
}
