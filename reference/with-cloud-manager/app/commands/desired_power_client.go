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
)

const desiredPowerUsage = `usage: cloud-manager assets desired-power TENANT PROJECT ACCOUNT REGION INSTANCE
       cloud-manager assets desired-power-set TENANT PROJECT ACCOUNT REGION INSTANCE REVISION < power.json`

func RunDesiredPowerClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(desiredPowerUsage)
	if len(args) < 6 {
		return usage
	}
	for _, id := range args[1:6] {
		if !models.ValidRequestSegment(id) {
			return usage
		}
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	plan := projecthttp.Request{
		Method: http.MethodGet, Status: http.StatusOK,
		Target: base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "assets", "instances",
			url.PathEscape(args[5]), "desired-power"),
	}
	plan.Target.RawQuery = url.Values{"account": {args[3]}, "region": {args[4]}}.Encode()
	switch args[0] {
	case "desired-power":
		if len(args) != 6 {
			return usage
		}
	case "desired-power-set":
		if len(args) != 7 || (args[6] != "0" && !validTagRevision(args[6])) {
			return usage
		}
		plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[6]), assets.DesiredPowerInputLimit
	default:
		return usage
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}
