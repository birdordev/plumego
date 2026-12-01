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
       cloud-manager assets desired-power-set TENANT PROJECT ACCOUNT REGION INSTANCE REVISION < power.json
       cloud-manager assets power-management TENANT PROJECT ACCOUNT REGION INSTANCE
       cloud-manager assets power-management-set TENANT PROJECT ACCOUNT REGION INSTANCE REVISION < mode.json`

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
	path, limit := "desired-power", assets.DesiredPowerInputLimit
	if args[0] == "power-management" || args[0] == "power-management-set" {
		path, limit = "power-management", assets.PowerManagementInputLimit
	}
	plan := projecthttp.Request{
		Method: http.MethodGet, Status: http.StatusOK,
		Target: base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "assets", "instances",
			url.PathEscape(args[5]), path),
	}
	plan.Target.RawQuery = url.Values{"account": {args[3]}, "region": {args[4]}}.Encode()
	switch args[0] {
	case "desired-power", "power-management":
		if len(args) != 6 {
			return usage
		}
	case "desired-power-set", "power-management-set":
		if len(args) != 7 || (args[6] != "0" && !validTagRevision(args[6])) {
			return usage
		}
		plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[6]), limit
	default:
		return usage
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}
