package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func runAssetAssignment(ctx context.Context, args []string, address, token string, output io.Writer, transport http.RoundTripper) error {
	if len(args) < 4 {
		return errors.New(assetsUsage)
	}
	input := inventory.OwnershipTransfer{AssetID: args[3]}
	flags := flag.NewFlagSet("assets assign-ownership", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&input.Account, "account", "", "")
	flags.StringVar(&input.Region, "region", "", "")
	flags.StringVar(&input.TargetProject, "target-project", "", "")
	kind := flags.String("kind", "", "")
	revision := flags.String("revision", "", "")
	if err := flags.Parse(args[4:]); err != nil || flags.NArg() != 0 {
		return errors.New(assetsUsage)
	}
	input.Kind = provider.Kind(*kind)
	version, err := strconv.ParseInt(*revision, 10, 64)
	if err != nil || version < 1 || strconv.FormatInt(version, 10) != *revision || !input.Valid() {
		return errors.New(assetsUsage)
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	target := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "assets", "ownership")
	return projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPatch, Status: http.StatusOK,
		Match: strconv.Quote(*revision), Body: body}, token, nil, output, transport)
}
