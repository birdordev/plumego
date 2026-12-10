package routers

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

func bareMetalBootOperationHints(receiptOp func(string, string) openapi.Op, submit openapi.Op) (openapi.Op, openapi.Op) {
	bareMetalPower := receiptOp("requestBareMetalPower", "Durably accepted bare metal power operation requiring independent approval")
	bareMetalPower.Params = submit.Params
	bareMetalPower.Responses["412"] = openapi.Response{Description: "Current asset ownership revision and valid inventory required"}
	bareMetalPower.Responses["429"] = submit.Responses["429"]
	bareMetalPower.Body = transport.ServiceCatalogBody([]string{"account", "region", "asset_id", "action"}, false)
	bareMetalPower.Body.Description = "Bare metal system UUID, site and account, plus power-on-bare-metal or shutdown-bare-metal. An optional deployment binds an approved PXE stage and installation to a new boot request atomically."
	bareMetalPower.Body.Content["application/json"].Schema.Properties["deployment"] = openapi.Schema{
		Type: "object",
		Properties: map[string]openapi.Schema{
			"stage_operation": openapi.String, "installer_id": openapi.String, "image_sha256": openapi.String,
		},
	}
	bareMetalPXE := receiptOp("requestBareMetalPXE", "Durably accepted one-time bare metal PXE boot request requiring independent approval")
	bareMetalPXE.Params = submit.Params
	bareMetalPXE.Responses["412"] = bareMetalPower.Responses["412"]
	bareMetalPXE.Responses["429"] = submit.Responses["429"]
	bareMetalPXE.Body = transport.ServiceCatalogBody([]string{"account", "region", "asset_id", "action"}, false)
	bareMetalPXE.Body.Description = "Bare metal system UUID, site and account, plus stage-bare-metal-pxe or cancel-bare-metal-pxe."
	return bareMetalPower, bareMetalPXE
}
