package commands

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/assets"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const managementTakeoverUsage = `usage: cloud-manager assets takeover TENANT PROJECT ACCOUNT REGION KIND ASSET
       cloud-manager assets takeover-request TENANT PROJECT ACCOUNT REGION KIND ASSET REVISION < request.json
       cloud-manager assets takeover-review TENANT PROJECT ACCOUNT REGION KIND ASSET < review.json`

func RunManagementTakeoverClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(managementTakeoverUsage)
	if len(args) < 7 {
		return usage
	}
	for _, argument := range args[1:7] {
		if !models.ValidRequestSegment(argument) {
			return usage
		}
	}
	if kind := provider.Kind(args[5]); kind != provider.Instance && !inventory.SupportsAssetKindManagement(kind) {
		return usage
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	base = base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "assets", args[5], url.PathEscape(args[6]), "management", "takeover")
	base.RawQuery = url.Values{"account": {args[3]}, "region": {args[4]}}.Encode()
	plan := projecthttp.Request{Target: base, Status: http.StatusOK}
	switch args[0] {
	case "takeover":
		if len(args) != 7 {
			return usage
		}
		plan.Method = http.MethodGet
	case "takeover-request":
		if len(args) != 8 || !validTagRevision(args[7]) {
			return usage
		}
		plan.Method, plan.Status, plan.Match = http.MethodPost, http.StatusAccepted, strconv.Quote(args[7])
		plan.InputLimit = assets.AssetManagementInputLimit
	case "takeover-review":
		if len(args) != 7 {
			return usage
		}
		plan.Method, plan.InputLimit = http.MethodPatch, assets.AssetManagementInputLimit
	default:
		return usage
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}
