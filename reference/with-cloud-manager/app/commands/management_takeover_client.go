package commands

import (
	"context"
	"errors"
	"flag"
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
       cloud-manager assets takeover-review TENANT PROJECT ACCOUNT REGION KIND ASSET < review.json
       cloud-manager assets takeover-list TENANT PROJECT [--account ACCOUNT] [--region REGION] [--kind KIND] [--limit COUNT] [--cursor CURSOR]
       cloud-manager assets takeover-history TENANT PROJECT [--status STATUS] [--account ACCOUNT] [--region REGION] [--kind KIND] [--limit COUNT] [--cursor CURSOR]
       cloud-manager assets takeover-get TENANT PROJECT REQUEST_ID`

func RunManagementTakeoverClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(managementTakeoverUsage)
	if len(args) > 0 {
		switch args[0] {
		case "takeover-list", "takeover-history", "takeover-get":
			plan, err := managementTakeoverReadRequest(args[0], args[1:], address, usage)
			if err != nil {
				return err
			}
			return projecthttp.Run(ctx, plan, token, input, output, transport)
		}
	}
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

func managementTakeoverReadRequest(command string, args []string, address string, usage error) (projecthttp.Request, error) {
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return projecthttp.Request{}, usage
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return projecthttp.Request{}, err
	}
	plan := projecthttp.Request{Target: base.JoinPath("v1", "tenants", url.PathEscape(args[0]), "projects", url.PathEscape(args[1]),
		"management-takeovers"), Method: http.MethodGet, Status: http.StatusOK}
	if command == "takeover-get" {
		if len(args) != 3 || len(args[2]) > 128 || !models.ValidRequestSegment(args[2]) || args[2] == "history" {
			return projecthttp.Request{}, usage
		}
		plan.Target = plan.Target.JoinPath(url.PathEscape(args[2]))
		return plan, nil
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	account, region := flags.String("account", "", ""), flags.String("region", "", "")
	kind, cursor := flags.String("kind", "", ""), flags.String("cursor", "", "")
	limit := flags.Int("limit", 50, "")
	var status string
	if command == "takeover-history" {
		plan.Target = plan.Target.JoinPath("history")
		flags.StringVar(&status, "status", "", "")
	}
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *limit < 1 || *limit > 200 || len(*cursor) > 1024 ||
		(*account != "" && !models.ValidRequestSegment(*account)) || (*region != "" && !models.ValidRequestSegment(*region)) ||
		(*kind != "" && *kind != string(provider.Instance) && !inventory.SupportsAssetKindManagement(provider.Kind(*kind))) ||
		!inventory.ValidTakeoverHistoryStatus(status) {
		return projecthttp.Request{}, usage
	}
	query := url.Values{"limit": {strconv.Itoa(*limit)}}
	for key, value := range map[string]string{"account": *account, "region": *region, "kind": *kind, "cursor": *cursor, "status": status} {
		if value != "" {
			query.Set(key, value)
		}
	}
	plan.Target.RawQuery = query.Encode()
	return plan, nil
}
