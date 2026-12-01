package kvmapp

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
)

const kvmVMHistoryRoute = kvmVMRoute + "/history"

func (h kvmHTTP) listVMHistory(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	after, limit, err := kvmHistoryPageQuery(r.URL.RawQuery, 20)
	if err != nil {
		return err
	}
	result, err := h.store.ListVMHistory(ctx, token, scope, site, router.Param(r, "vm"), after, limit)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, result)
	return nil
}

func kvmVMHistoryHint(operation func(string, string, string, bool) openapi.Op) openapi.Op {
	op := operation("listKVMVMHistory", "200", "Versioned lifecycle events for the same VM across placements", false)
	op.Params = []openapi.Param{
		{Name: "after", In: "query", Description: "The continuation from an earlier page of this VM's history", Schema: openapi.String},
		{Name: "limit", In: "query", Description: "default 20, maximum 100", Schema: openapi.Integer},
	}
	event := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"revision": openapi.String, "host": openapi.String, "placement_id": openapi.String, "actor": openapi.String,
		"action": openapi.String, "state": openapi.String, "observation": openapi.String, "occurred_at": {Type: "string", Format: "date-time"},
	}}
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"vm_id": {Type: "string", Format: "uuid"}, "snapshot_revision": openapi.String, "events": {Type: "array", Items: &event}, "next": openapi.String,
	}}
	response := op.Responses["200"]
	response.Content = map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}},
	}
	op.Responses["200"] = response
	op.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters"}
	op.Responses["412"] = openapi.Response{Description: "The history cursor does not match this VM or is ahead of the current revision"}
	return op
}
