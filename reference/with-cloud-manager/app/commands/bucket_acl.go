package commands

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

func runBucketACLClient(ctx context.Context, args []string, address, token string, output io.Writer, transport http.RoundTripper) error {
	if len(args) < 4 || !provider.ValidBucketAssetID(args[3]) {
		return errors.New(assetsUsage)
	}
	flags := flag.NewFlagSet("assets bucket-acl", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	account := flags.String("account", "", "")
	if flags.Parse(args[4:]) != nil || flags.NArg() != 0 || !models.ValidRequestSegment(*account) {
		return errors.New(assetsUsage)
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	target := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]),
		"assets", "object-buckets", url.PathEscape(args[3]), "acl")
	target.RawQuery = url.Values{"account": {*account}}.Encode()
	return projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, token, nil, output, transport)
}
