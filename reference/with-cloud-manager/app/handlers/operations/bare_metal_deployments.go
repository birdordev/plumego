package operationhttp

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

const DeploymentsRoute = "/v1/tenants/:tenant/projects/:project/bare-metal/deployments"
const DeploymentRoute = DeploymentsRoute + "/:deployment"
const DeploymentReceiptRoute = DeploymentRoute + "/receipt"
const ReclaimsRoute = "/v1/tenants/:tenant/projects/:project/bare-metal/reclaims"
const ReclaimRoute = ReclaimsRoute + "/:reclaim"

func BareMetalDeploymentHints(hints map[string]openapi.Op, op func(string, string, string, bool) openapi.Op) {
	register := op("registerBareMetalDeployment", "201", "Deployment linked to confirmed PXE and a boot operation awaiting approval", true)
	register.Body = transport.ServiceCatalogBody([]string{"stage_operation", "boot_operation", "image_sha256", "installer_id"}, false)
	register.Responses["412"] = openapi.Response{Description: "account or asset generation changed"}
	hints["POST "+DeploymentsRoute] = register
	hints["GET "+DeploymentRoute] = op("getBareMetalDeployment", "200", "View the deployment and installation receipt, including installed receipts bound to a completed reclaim handoff in the original project", false)
	receipt := op("recordBareMetalDeploymentReceipt", "200", "Installation result and evidence digest registered", true)
	receipt.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	receipt.Body = transport.ServiceCatalogBody([]string{"system_id", "image_sha256", "result", "evidence_sha256"}, false)
	receipt.Responses["412"] = register.Responses["412"]
	hints["POST "+DeploymentReceiptRoute] = receipt
}

func BareMetalReclaimHints(hints map[string]openapi.Op, op func(string, string, string, bool) openapi.Op) {
	start := op("requestBareMetalReclaim", "202", "Registered and blocks power and boot-configuration operations for the same device", true)
	start.Params = []openapi.Param{
		{Name: "If-Match", In: "header", Required: true, Schema: openapi.String},
		{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String},
	}
	start.Body = transport.ServiceCatalogBody([]string{"account", "region", "system_id", "sanitizer_id"}, false)
	stale := openapi.Response{Description: "asset or authorization generation changed"}
	start.Responses["412"] = stale
	hints["POST "+ReclaimsRoute] = start
	hints["GET "+ReclaimRoute] = op("getBareMetalReclaim", "200", "Reclaim status, evidence digest, and evidence_stale when a later observation interrupted offline evidence", false)
	current := op("getCurrentBareMetalReclaim", "200", "Current reclaim with evidence_stale when offline evidence was interrupted; reclaim is null when idle", false)
	for _, name := range []string{"account", "region", "system_id"} {
		current.Params = append(current.Params, openapi.Param{Name: name, In: "query", Required: true, Schema: openapi.String})
	}
	current.Responses["400"] = openapi.Response{Description: "device coordinates missing, duplicated, or malformed"}
	hints["GET "+ReclaimsRoute+"/current"] = current
	review := op("reviewBareMetalReclaim", "200", "An independent approver approves or rejects", true)
	review.Body = transport.ServiceCatalogBody([]string{"decision"}, false)
	review.Responses["412"] = stale
	hints["POST "+ReclaimRoute+"/approval"] = review
	claim := op("claimBareMetalReclaim", "200", "A designated site service claims sanitization authorization once", true)
	claim.Body = transport.ServiceCatalogBody([]string{"system_id"}, false)
	claim.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	claim.Responses["412"] = stale
	hints["POST "+ReclaimRoute+"/claim"] = claim
	receipt := op("recordBareMetalReclaim", "200", "Sanitization evidence and the shutdown observations for this round have been verified", true)
	receipt.Body = transport.ServiceCatalogBody([]string{"system_id", "evidence_sha256"}, false)
	receipt.Security = claim.Security
	receipt.Responses["412"] = stale
	receipt.Responses["409"] = openapi.Response{Description: "Reclaim cannot be verified or the submitted digest was already used for reclaim evidence in this tenant"}
	hints["POST "+ReclaimRoute+"/receipt"] = receipt
	recovery := op("requestBareMetalReclaimRecovery", "200", "Record distinct isolation and sanitization evidence pending independent approval", true)
	recovery.Body = transport.ServiceCatalogBody([]string{"recovery_id", "system_id", "isolation_sha256", "evidence_sha256"}, false)
	recovery.Responses["412"] = stale
	hints["POST "+ReclaimRoute+"/recovery"] = recovery
	decision := op("reviewBareMetalReclaimRecovery", "200", "Confirm recovery evidence or reject the request", true)
	decision.Body = transport.ServiceCatalogBody([]string{"recovery_id", "decision"}, false)
	decision.Responses["412"] = stale
	decision.Responses["409"] = openapi.Response{Description: "Recovery evidence is invalid, offline evidence was interrupted after the request, or a submitted digest was already used in this tenant"}
	hints["POST "+ReclaimRoute+"/recovery/approval"] = decision
}
