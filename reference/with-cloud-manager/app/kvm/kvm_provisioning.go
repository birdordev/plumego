package kvmapp

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/kvm"
)

const kvmProvisioningHostsRoute = kvmProjectRoute + "/provisioning-hosts"
const kvmProvisioningStatusRoute = kvmPlacementRoute + "/provisioning"

func (h kvmHTTP) listProvisioningHosts(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, _ string) error {
	query, err := kvmInventoryQuery(r.URL.RawQuery)
	if err != nil {
		return err
	}
	page, err := h.store.ListProvisioningHosts(ctx, token, scope, query)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, page)
	return nil
}

func (h kvmHTTP) listBootImages(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	query, err := kvmInventoryQuery(r.URL.RawQuery)
	if err != nil || query.Site != "" {
		return kvm.ErrInvalid
	}
	page, err := h.store.ListBootImages(ctx, token, scope, site, query.After, query.Limit)
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, page)
	return nil
}

func (h kvmHTTP) getProvisioningStatus(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope, site string) error {
	result, err := h.store.GetProvisioningStatus(ctx, token, scope, site, router.Param(r, "placement"))
	if err != nil {
		return err
	}
	h.write(w, r, http.StatusOK, result)
	return nil
}

func kvmProvisioningHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct{ route, id, description string }{
		{kvmProvisioningHostsRoute, "listKVMProvisioningHosts", "Project executors read hosts, networks, and storage pools that are still reported as valid. Reservations re-check the actual remaining capacity."},
		{kvmBootImagesRoute, "listKVMBootImages", "Project members page through raw images registered at the site."},
	} {
		op := operation(item.id, "200", item.description, false)
		op.Params = []openapi.Param{
			{Name: "after", In: "query", Schema: openapi.String, Description: "The next from the previous page."},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
		}
		if item.route == kvmProvisioningHostsRoute {
			op.Params = append(op.Params, openapi.Param{Name: "site", In: "query", Schema: openapi.String})
		}
		op.Responses["400"] = openapi.Response{Description: "invalid query parameters"}
		hints["GET "+item.route] = op
	}
	hints["GET "+kvmProvisioningStatusRoute] = operation("getKVMProvisioningStatus", "200",
		"The original reserving principal reads the reservation status and the submitted VM ID. The same VM ID is kept after a cold migration.", false)
}
