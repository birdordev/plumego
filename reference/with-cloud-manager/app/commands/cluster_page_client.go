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
	"with-cloud-manager/app/models"
)

func runClusterPageClient(ctx context.Context, args []string, address, token string, output io.Writer, transport http.RoundTripper, segment string, maxItems int) error {
	usage := errors.New(assetsUsage)
	if len(args) < 4 || !models.ValidRequestSegment(args[3]) || len(args[3]) > 128 {
		return usage
	}
	flags := flag.NewFlagSet("assets "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	account, region := flags.String("account", "", ""), flags.String("region", "", "")
	snapshot := flags.String("snapshot", "", "")
	offset, limit := flags.Int("offset", 0, ""), flags.Int("limit", 50, "")
	if flags.Parse(args[4:]) != nil || flags.NArg() != 0 || !models.ValidRequestSegment(*account) ||
		!models.ValidRequestSegment(*region) || len(*region) > 128 ||
		*limit < 1 || *limit > 100 || *offset < 0 || *offset > maxItems ||
		(*offset != 0 || *snapshot != "") && len(*snapshot) != 36 {
		return usage
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	target := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]),
		"assets", "kubernetes-clusters", url.PathEscape(args[3]), segment)
	query := url.Values{"account": {*account}, "region": {*region}, "limit": {strconv.Itoa(*limit)}}
	if *snapshot != "" {
		query.Set("snapshot", *snapshot)
		query.Set("offset", strconv.Itoa(*offset))
	}
	target.RawQuery = query.Encode()
	return projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}, token, nil, output, transport)
}
