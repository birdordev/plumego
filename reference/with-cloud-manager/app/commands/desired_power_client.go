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
	command := versionedAssetCommand{resource: "instances", path: "desired-power", name: "desired-power",
		inputLimit: assets.DesiredPowerInputLimit, usage: desiredPowerUsage}
	if len(args) > 0 && (args[0] == "power-management" || args[0] == "power-management-set") {
		command.path, command.name, command.inputLimit = "power-management", "power-management", assets.PowerManagementInputLimit
	}
	return runVersionedAssetClient(ctx, args, address, token, input, output, transport, command)
}

const volumeManagementUsage = `usage: cloud-manager assets volume-management TENANT PROJECT ACCOUNT REGION VOLUME
       cloud-manager assets volume-management-set TENANT PROJECT ACCOUNT REGION VOLUME REVISION < mode.json`

func RunVolumeManagementClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	command := versionedAssetCommand{resource: "volumes", path: "management", name: "volume-management",
		inputLimit: assets.VolumeManagementInputLimit, usage: volumeManagementUsage}
	return runVersionedAssetClient(ctx, args, address, token, input, output, transport, command)
}

type versionedAssetCommand struct {
	resource, path, name, usage string
	inputLimit                  int
}

func runVersionedAssetClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer,
	transport http.RoundTripper, command versionedAssetCommand) error {
	usage := errors.New(command.usage)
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
		Target: base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "assets", command.resource,
			url.PathEscape(args[5]), command.path),
	}
	plan.Target.RawQuery = url.Values{"account": {args[3]}, "region": {args[4]}}.Encode()
	switch args[0] {
	case command.name:
		if len(args) != 6 {
			return usage
		}
	case command.name + "-set":
		if len(args) != 7 || (args[6] != "0" && !validTagRevision(args[6])) {
			return usage
		}
		plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[6]), command.inputLimit
	default:
		return usage
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}
