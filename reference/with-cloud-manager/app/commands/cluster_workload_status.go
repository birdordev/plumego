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
)

func runClusterWorkloadStatusClient(ctx context.Context, args []string, address, token string, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(assetsUsage)
	if len(args) < 4 || !models.ValidRequestSegment(args[3]) || len(args[3]) > 128 {
		return usage
	}
	flags := flag.NewFlagSet("assets cluster-workload-status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	account, region := flags.String("account", "", ""), flags.String("region", "", "")
	if flags.Parse(args[4:]) != nil || flags.NArg() != 0 || !models.ValidRequestSegment(*account) ||
		!models.ValidRequestSegment(*region) || len(*region) > 128 {
		return usage
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	target := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]),
		"assets", "kubernetes-clusters", url.PathEscape(args[3]), "workloads", "status")
	target.RawQuery = url.Values{"account": {*account}, "region": {*region}}.Encode()
	return projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, token, nil, output, transport)
}
