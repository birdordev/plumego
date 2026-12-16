package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

type connectorPreflightHTTP[C preflightCatalog, I preflightInput[C]] struct {
	preflights                          connectorPreflights[C, I]
	segment, operationName, description string
	requestFields                       []string
	requestOptions                      map[string]openapi.Schema
	catalogLimit, receiptLimit          int64
}

func (h connectorPreflightHTTP[C, I]) route() string { return connectorRoute + "/" + h.segment }

func (h connectorPreflightHTTP[C, I]) item() string { return h.route() + "-preflights/:preflight" }

func (h connectorPreflightHTTP[C, I]) register(app *core.App, store Store) error {
	var renewErr error
	if h.preflights.renewable {
		renewErr = app.Post(h.item()+"/renew", handler(store, app.Logger(), http.StatusOK, h.renew))
	}
	return errors.Join(
		renewErr,
		app.Get(h.route()+"-targets", handler(store, app.Logger(), http.StatusOK, h.list)),
		app.Post(h.route()+"-preflights", handler(store, app.Logger(), http.StatusCreated, h.request)),
		app.Get(h.item(), handler(store, app.Logger(), http.StatusOK, h.get)),
		app.Post(h.item()+"/submit", handler(store, app.Logger(), http.StatusCreated, h.submit)),
		app.Post(h.route()+"-preflight-claim", handler(store, app.Logger(), http.StatusOK, h.claim)),
		app.Put(h.item()+"/receipt", handler(store, app.Logger(), http.StatusOK, h.settle)),
	)
}

func podmanPreflightHTTP() connectorPreflightHTTP[PodmanTargets, PodmanPreflightInput] {
	return connectorPreflightHTTP[PodmanTargets, PodmanPreflightInput]{
		preflights: podmanPreflights(), segment: "podman", operationName: "Podman", description: "Podman resource operations",
		requestFields: []string{"id", "profile", "generation", "action", "resource"}, catalogLimit: 48 << 10, receiptLimit: localOperationBodyLimit,
	}
}

func containerLifecyclePreflightHTTP() connectorPreflightHTTP[containerLifecycleTargets, containerLifecyclePreflightInput] {
	return connectorPreflightHTTP[containerLifecycleTargets, containerLifecyclePreflightInput]{
		preflights: containerLifecyclePreflights(), segment: containerLifecycleSegment,
		operationName: "ContainerLifecycle", description: "standalone container lifecycle operations",
		requestFields: []string{"id", "profile", "generation", "action"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func retirementPreflightHTTP() connectorPreflightHTTP[RetirementTargets, RetirementPreflightInput] {
	return connectorPreflightHTTP[RetirementTargets, RetirementPreflightInput]{
		preflights: retirementPreflights(), segment: "retirement", operationName: "Retirement", description: "site retirement",
		requestFields: []string{"id", "profile", "generation", "recovery_point", "recovery_sha256", "protect_until"},
		catalogLimit:  MaxReportBytes, receiptLimit: localOperationPlanLimit,
	}
}

func nativeLNMPPreflightHTTP() connectorPreflightHTTP[NativeLNMPTargets, NativeLNMPPreflightInput] {
	return connectorPreflightHTTP[NativeLNMPTargets, NativeLNMPPreflightInput]{
		preflights: nativeLNMPPreflights(), segment: "native-lnmp", operationName: "NativeLNMP", description: "native LNMP releases",
		requestFields: []string{"id", "profile", "generation", "action"}, catalogLimit: 48 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func composeCatalogHTTP() connectorPreflightHTTP[composeCatalogTargets, composeCatalogInput] {
	return connectorPreflightHTTP[composeCatalogTargets, composeCatalogInput]{
		preflights: composeCatalogPreflights(), segment: "compose", operationName: "ComposeSite", description: "versioned Compose site deployments and named volume cleanup",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 256 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func gatewayReleasePreflightHTTP() connectorPreflightHTTP[gatewayReleaseTargets, gatewayReleaseInput] {
	return connectorPreflightHTTP[gatewayReleaseTargets, gatewayReleaseInput]{
		preflights: gatewayReleasePreflights(), segment: gatewayReleaseSegment, operationName: "GatewayRelease",
		description: "managed gateway candidate versions", requestFields: []string{"id", "profile", "generation"},
		catalogLimit: 16 << 10, receiptLimit: 32 << 10,
	}
}

func firewallPreflightHTTP() connectorPreflightHTTP[firewallTargets, firewallPreflightInput] {
	return connectorPreflightHTTP[firewallTargets, firewallPreflightInput]{
		preflights: firewallPreflights(), segment: "firewall", operationName: "Firewall", description: "guarded firewall changes",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 16 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func nativeLNMPProvisionPreflightHTTP() connectorPreflightHTTP[nativeLNMPProvisionTargets, nativeLNMPProvisionPreflightInput] {
	return connectorPreflightHTTP[nativeLNMPProvisionTargets, nativeLNMPProvisionPreflightInput]{
		preflights: nativeLNMPProvisionPreflights(), segment: nativeLNMPProvisionSegment, operationName: "NativeLNMPProvision", description: "native LNMP site provisioning",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 16 << 10, receiptLimit: 144 << 10,
	}
}

func nativeLNMPDatabasePreflightHTTP() connectorPreflightHTTP[nativeLNMPDatabaseTargets, nativeLNMPDatabasePreflightInput] {
	return connectorPreflightHTTP[nativeLNMPDatabaseTargets, nativeLNMPDatabasePreflightInput]{
		preflights: nativeLNMPDatabasePreflights(), segment: nativeLNMPDatabaseSegment, operationName: "NativeLNMPDatabase", description: "native LNMP database initialization",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func nativeLNMPPackagePreflightHTTP() connectorPreflightHTTP[nativeLNMPPackageTargets, nativeLNMPPackagePreflightInput] {
	return connectorPreflightHTTP[nativeLNMPPackageTargets, nativeLNMPPackagePreflightInput]{
		preflights: nativeLNMPPackagePreflights(), segment: nativeLNMPPackageSegment, operationName: "NativeLNMPPackage", description: "native LNMP package installation",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 4 << 10, receiptLimit: 144 << 10,
	}
}

func projectRuntimePreflightHTTP() connectorPreflightHTTP[projectRuntimeTargets, projectRuntimePreflightInput] {
	return connectorPreflightHTTP[projectRuntimeTargets, projectRuntimePreflightInput]{
		preflights: projectRuntimePreflights(), segment: projectRuntimeSegment, operationName: "ProjectRuntime", description: "native project runtime installations",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 96 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func projectReleasePreflightHTTP() connectorPreflightHTTP[projectReleaseTargets, projectReleasePreflightInput] {
	limits := openapi.Schema{Type: "object",
		Properties: map[string]openapi.Schema{"memory_mib": openapi.Integer, "cpu_milli": openapi.Integer}}
	return connectorPreflightHTTP[projectReleaseTargets, projectReleasePreflightInput]{
		preflights: projectReleasePreflights(), segment: projectReleaseSegment, operationName: "ProjectRelease", description: "native project releases, service actions and retired data protection",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 192 << 10, receiptLimit: localOperationPlanLimit,
		requestOptions: map[string]openapi.Schema{
			"limits": limits,
			"data_reclaim": {Type: "object", Properties: map[string]openapi.Schema{
				"operation": openapi.String,
				"snapshot": {Type: "object",
					Properties: map[string]openapi.Schema{"id": openapi.String, "manifest_sha256": openapi.String,
						"payload_sha256": openapi.String, "bytes": openapi.Integer}},
			}},
			"data_seed": {Type: "object", Properties: map[string]openapi.Schema{
				"project": openapi.String,
				"source": {Type: "object", Properties: map[string]openapi.Schema{
					"operation": openapi.String, "plan_sha256": openapi.String, "tree_sha256": openapi.String,
				}},
			}},
			"data_restore": {Type: "object", Properties: map[string]openapi.Schema{
				"reference_at": openapi.String,
				"objectives": {Type: "object", Properties: map[string]openapi.Schema{
					"max_rpo_ms": openapi.Integer, "max_rto_ms": openapi.Integer,
				}},
				"source": {Type: "object", Properties: map[string]openapi.Schema{
					"operation": openapi.String, "snapshot": {Type: "object", Properties: map[string]openapi.Schema{
						"id": openapi.String, "manifest_sha256": openapi.String, "payload_sha256": openapi.String, "bytes": openapi.Integer}},
				}},
			}},
			"registration": {Type: "object",
				Properties: map[string]openapi.Schema{"name": openapi.String, "version": openapi.String, "limits": limits,
					"upload": {Type: "object", Properties: map[string]openapi.Schema{"id": openapi.String, "workspace": openapi.String,
						"generation": openapi.String, "path": openapi.String, "sha256": openapi.String, "size": openapi.Integer}}}},
		},
	}
}

func certificatePreflightHTTP() connectorPreflightHTTP[certificateTargets, certificatePreflightInput] {
	return connectorPreflightHTTP[certificateTargets, certificatePreflightInput]{
		preflights: certificatePreflights(), segment: "certificate", operationName: "CertificateBinding", description: "site certificate binding",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func certificateACMEPreflightHTTP() connectorPreflightHTTP[acmeCertificateTargets, acmeCertificatePreflightInput] {
	return connectorPreflightHTTP[acmeCertificateTargets, acmeCertificatePreflightInput]{
		preflights: certificateACMEPreflights(), segment: certificateACMESegment, operationName: "CertificateACME", description: "site ACME issuance",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func certificateSelfSignedPreflightHTTP() connectorPreflightHTTP[selfSignedCertificateTargets, selfSignedCertificatePreflightInput] {
	return connectorPreflightHTTP[selfSignedCertificateTargets, selfSignedCertificatePreflightInput]{
		preflights: certificateSelfSignedPreflights(), segment: certificateSelfSignedSegment,
		operationName: "CertificateSelfSigned", description: "site self-signed certificate issuance",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func pvcRecoveryPreflightHTTP() connectorPreflightHTTP[pvcRecoveryTargets, pvcRecoveryPreflightInput] {
	return connectorPreflightHTTP[pvcRecoveryTargets, pvcRecoveryPreflightInput]{
		preflights: pvcRecoveryPreflights(), segment: pvcRecoverySegment, operationName: "PVCRecovery", description: "PVC file recovery",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func pitrPreflightHTTP() connectorPreflightHTTP[pitrTargets, pitrPreflightInput] {
	return connectorPreflightHTTP[pitrTargets, pitrPreflightInput]{
		preflights: pitrPreflights(), segment: pitrSegment, operationName: "DatabasePITR", description: "database point-in-time recovery",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func clickHousePreflightHTTP() connectorPreflightHTTP[clickHouseTargets, clickHousePreflightInput] {
	return connectorPreflightHTTP[clickHouseTargets, clickHousePreflightInput]{
		preflights: clickHousePreflights(), segment: clickHouseSegment, operationName: "ClickHouseRecovery", description: "ClickHouse recovery",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func cacheAOFPreflightHTTP() connectorPreflightHTTP[cacheAOFTargets, cacheAOFPreflightInput] {
	return connectorPreflightHTTP[cacheAOFTargets, cacheAOFPreflightInput]{
		preflights: cacheAOFPreflights(), segment: cacheAOFSegment, operationName: "CacheAOFRecovery", description: "cache AOF recovery",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func siteRecoveryPreflightHTTP() connectorPreflightHTTP[siteRecoveryTargets, siteRecoveryPreflightInput] {
	return connectorPreflightHTTP[siteRecoveryTargets, siteRecoveryPreflightInput]{
		preflights: siteRecoveryPreflights(), segment: siteRecoverySegment, operationName: "SiteRecoveryDrill", description: "isolated website and database recovery drills",
		requestFields: []string{"id", "profile", "generation"}, catalogLimit: 32 << 10, receiptLimit: localOperationPlanLimit,
	}
}

func (h connectorPreflightHTTP[C, I]) list(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return h.preflights.catalogFor(ctx, store, req.token, req.scope, req.id)
}

func (h connectorPreflightHTTP[C, I]) request(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input I
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return h.preflights.request(ctx, store, req.token, req.scope, req.id, input)
}

func (h connectorPreflightHTTP[C, I]) get(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return h.preflights.get(ctx, store, req.token, req.scope, req.id, id)
}

func (h connectorPreflightHTTP[C, I]) submit(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input struct {
		SHA256 string `json:"sha256"`
	}
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	if !validSHA(input.SHA256) {
		return nil, ErrInvalid
	}
	return h.preflights.submit(ctx, store, req.token, req.scope, req.id, id, input.SHA256)
}

func (h connectorPreflightHTTP[C, I]) claim(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input C
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: h.catalogLimit}); err != nil {
		return nil, err
	}
	return h.preflights.claim(ctx, store, req.token, req.scope, req.id, input)
}

func (h connectorPreflightHTTP[C, I]) settle(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var receipt connectorPreflightReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &receipt, contract.JSONRequestOptions{MaxBytes: h.receiptLimit}); err != nil {
		return nil, err
	}
	if err := h.preflights.settle(ctx, store, req.token, req.scope, req.id, id, receipt); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

type preflightRenewal[C any] struct {
	Targets C      `json:"targets"`
	Lease   string `json:"lease"`
}

func (h connectorPreflightHTTP[C, I]) renew(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input preflightRenewal[C]
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: h.catalogLimit}); err != nil {
		return nil, err
	}
	if err := h.preflights.renew(ctx, store, req.token, req.scope, req.id, id, input.Lease, input.Targets); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

func (h connectorPreflightHTTP[C, I]) hints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	if h.preflights.renewable {
		op := operation("renew"+h.operationName+"Preflight", "200", "Renew a leased read-only preflight and refresh its target catalog", true)
		op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		op.Body = transport.ServiceCatalogBody([]string{"lease", "targets"}, true)
		op.Responses["400"] = openapi.Response{Description: "Invalid lease or catalog"}
		op.Responses["409"] = openapi.Response{Description: "Expired lease or changed target"}
		hints["POST "+h.item()+"/renew"] = op
	}
	for _, spec := range []struct {
		method, route, id, status, description string
		required                               []string
		agent                                  bool
	}{
		{"GET", h.route() + "-targets", "list" + h.operationName + "PreflightTargets", "200", "List registered targets for " + h.description, nil, false},
		{"POST", h.route() + "-preflights", "request" + h.operationName + "Preflight", "201", "Request a read-only check for " + h.description, h.requestFields, false},
		{"GET", h.item(), "get" + h.operationName + "Preflight", "200", "Read the preflight of the current requester", nil, false},
		{"POST", h.item() + "/submit", "submit" + h.operationName + "Preflight", "201", "Submit the exact preflight plan for independent approval", []string{"sha256"}, false},
		{"POST", h.route() + "-preflight-claim", "claim" + h.operationName + "Preflight", "200", "Publish available targets and lease a read-only preflight", nil, true},
		{"PUT", h.item() + "/receipt", "settle" + h.operationName + "Preflight", "200", "Settle a leased preflight for " + h.description, []string{"lease", "status"}, true},
	} {
		op := operation(spec.id, spec.status, spec.description, spec.method != "GET")
		if spec.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if spec.method != "GET" {
			op.Body = transport.ServiceCatalogBody(spec.required, true)
		}
		if spec.route == h.route()+"-preflights" {
			for key, field := range h.requestOptions {
				op.Body.Content["application/json"].Schema.Properties[key] = field
			}
		}
		op.Responses["400"] = openapi.Response{Description: "Invalid target, plan or request"}
		op.Responses["404"] = openapi.Response{Description: "Connector or active preflight unavailable to the requester"}
		op.Responses["409"] = openapi.Response{Description: "Stale, changed or ineligible preflight"}
		hints[spec.method+" "+spec.route] = op
	}
}
