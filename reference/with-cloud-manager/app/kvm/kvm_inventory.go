package kvmapp

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/kvm"
)

const kvmProjectHostsRoute = kvmProjectRoute + "/hosts"
const kvmProjectVMsRoute = kvmProjectRoute + "/vms"

func (h kvmHTTP) listProjectHosts(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, _ string) error {
	query, err := kvmInventoryQuery(r.URL.RawQuery)
	if err != nil {
		return err
	}
	page, err := h.store.ListHosts(ctx, token, scope, query)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, page)
	return nil
}

func (h kvmHTTP) listProjectVMs(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, _ string) error {
	query, err := kvmInventoryQuery(r.URL.RawQuery)
	if err != nil {
		return err
	}
	page, err := h.store.ListVMs(ctx, token, scope, query)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, page)
	return nil
}

func kvmInventoryQuery(raw string) (kvm.InventoryQuery, error) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return kvm.InventoryQuery{}, kvm.ErrInvalid
	}
	result := kvm.InventoryQuery{Limit: 50}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return kvm.InventoryQuery{}, kvm.ErrInvalid
		}
		switch key {
		case "site":
			result.Site = values[0]
		case "after":
			result.After = values[0]
		case "limit":
			result.Limit, err = strconv.Atoi(values[0])
			if err != nil {
				return kvm.InventoryQuery{}, kvm.ErrInvalid
			}
		default:
			return kvm.InventoryQuery{}, kvm.ErrInvalid
		}
	}
	return result, nil
}

func kvmInventoryHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct {
		path, id, description string
		fields                map[string]openapi.Schema
	}{
		{kvmProjectHostsRoute, "listProjectKVMHosts", "Project host summaries ordered by site and host ID.", map[string]openapi.Schema{
			"id": openapi.String, "site": openapi.String, "failure_domain": openapi.String, "fence_state": openapi.String,
			"draining": {Type: "boolean"}, "reported_at": {Type: "string", Format: "date-time"},
		}},
		{kvmProjectVMsRoute, "listProjectKVMVMs", "Project virtual machine summaries ordered by site and VM UUID, including current placement and state.", map[string]openapi.Schema{
			"id": {Type: "string", Format: "uuid"}, "site": openapi.String, "host": openapi.String,
			"state": openapi.String, "ipv4": {Type: "string", Format: "ipv4"},
		}},
	} {
		op := operation(item.id, "200", item.description+" Returns next when more records follow.", false)
		op.Params = []openapi.Param{
			{Name: "site", In: "query", Schema: openapi.String, Description: "Query only this site. Defaults to the whole project."},
			{Name: "after", In: "query", Schema: openapi.String, Description: "The next returned by the previous page of the same list."},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
		}
		entry := openapi.Schema{Type: "object", Properties: item.fields}
		page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"items": {Type: "array", Items: &entry}, "next": openapi.String,
		}}
		response := op.Responses["200"]
		response.Content = map[string]openapi.MediaType{
			"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}},
		}
		op.Responses["200"] = response
		op.Responses["400"] = openapi.Response{Description: "Invalid pagination parameters or site identifier."}
		hints["GET "+item.path] = op
	}
}
