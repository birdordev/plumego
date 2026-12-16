package localruntime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
)

const Route = "/v1/tenants/:tenant/projects/:project/local-connectors"
const connectorRoute = Route + "/:connector"
const observationRoute = connectorRoute + "/observation"

func Register(app *core.App, store Store) error {
	return errors.Join(
		app.Get(Route, handler(store, app.Logger(), http.StatusOK, list)),
		app.Post(Route, handler(store, app.Logger(), http.StatusCreated, register)),
		app.Get(connectorRoute, handler(store, app.Logger(), http.StatusOK, get)),
		app.Delete(connectorRoute, handler(store, app.Logger(), http.StatusOK, revoke)),
		app.Get(observationRoute, handler(store, app.Logger(), http.StatusOK, binding)),
		app.Put(observationRoute, handler(store, app.Logger(), http.StatusOK, publish)),
		app.Get(registryPolicyRoute, handler(store, app.Logger(), http.StatusOK, readRegistryPolicy)),
		app.Put(registryPolicyRoute, handler(store, app.Logger(), http.StatusOK, updateRegistryPolicy)),
		registerOperations(app, store),
		app.Get(recoveryLedgerRoute, handler(store, app.Logger(), http.StatusOK, readRecoveryLedger)),
		app.Get(nativeProjectsRoute, handler(store, app.Logger(), http.StatusOK, listNativeProjects)),
		app.Get(nativeProjectRoute, handler(store, app.Logger(), http.StatusOK, getNativeProject)),
		app.Get(composeProjectHistoryRoute, handler(store, app.Logger(), http.StatusOK, readComposeProjectHistory)),
		app.Get(hostHistoryRoute, handler(store, app.Logger(), http.StatusOK, readHostHistory)),
		app.Get(diagnosticTimelineRoute, handler(store, app.Logger(), http.StatusOK, readDiagnostics)),
		app.Get(hostMetricHistoryRoute, handler(store, app.Logger(), http.StatusOK, readHostMetricHistory)),
		app.Get(deliveryCatalogRoute, handler(store, app.Logger(), http.StatusOK, getDeliveryCatalog)),
		registerContainerMonitoring(app, store),
		registerContainerLogs(app, store),
		registerProjectLogs(app, store),
		registerDatabaseCatalog(app, store, postgresCatalogSegment, false),
		registerDatabaseCatalog(app, store, mysqlCatalogSegment, true),
		app.Get(websiteCertificatesRoute, handler(store, app.Logger(), http.StatusOK, listWebsiteCertificates)),
		app.Get(websiteCertificateHistoryRoute, handler(store, app.Logger(), http.StatusOK, listWebsiteCertificateHistory)),
		app.Put(websiteCertificatesRoute, handler(store, app.Logger(), http.StatusOK, publishWebsiteCertificates)),
		registerWebsiteTrafficRoutes(app, store),
		registerWebsiteTrafficRules(app, store),
		registerHostThresholdRules(app, store),
		app.Get(firewallScanCorrelationRoute, handler(store, app.Logger(), http.StatusOK, readFirewallScanCorrelations)),
		app.Put(firewallScanRoute, handler(store, app.Logger(), http.StatusOK, publishFirewallScan)),
		app.Get(siteMalwareRoute, handler(store, app.Logger(), http.StatusOK, readSiteMalware)),
		app.Put(siteMalwareRoute, handler(store, app.Logger(), http.StatusOK, publishSiteMalware)),
		app.Put(siteIntegrityRoute, handler(store, app.Logger(), http.StatusOK, publishSiteIntegrity)),
		podmanPreflightHTTP().register(app, store),
		dockerResourcePreflightHTTP().register(app, store),
		containerLifecyclePreflightHTTP().register(app, store),
		retirementPreflightHTTP().register(app, store),
		nativeLNMPPreflightHTTP().register(app, store),
		composeCatalogHTTP().register(app, store),
		gatewayReleasePreflightHTTP().register(app, store),
		firewallPreflightHTTP().register(app, store),
		projectRuntimePreflightHTTP().register(app, store),
		nativeLNMPPackagePreflightHTTP().register(app, store),
		nativeLNMPDatabasePreflightHTTP().register(app, store),
		nativeLNMPProvisionPreflightHTTP().register(app, store),
		projectReleasePreflightHTTP().register(app, store),
		certificatePreflightHTTP().register(app, store),
		certificateACMEPreflightHTTP().register(app, store),
		certificateSelfSignedPreflightHTTP().register(app, store),
		pvcRecoveryPreflightHTTP().register(app, store),
		pitrPreflightHTTP().register(app, store),
		clickHousePreflightHTTP().register(app, store),
		cacheAOFPreflightHTTP().register(app, store),
		siteRecoveryPreflightHTTP().register(app, store),
		registerWorkspaceReads(app, store),
		registerWorkspaceEdits(app, store),
		registerWorkspaceRecycle(app, store),
		registerWorkspaceCopy(app, store),
		registerWorkspaceArchive(app, store),
		registerWorkspaceUploads(app, store),
		registerWorkspaceUploadQuota(app, store),
	)
}

type request struct {
	token string
	scope identity.Scope
	id    string
}

type action func(context.Context, Store, *http.Request, request) (any, error)

func handler(store Store, logger plumelog.StructuredLogger, status int, run action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		req := request{token: token, scope: identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}, id: router.Param(r, "connector")}
		if !models.ValidRequestSegment(req.scope.Tenant) || !models.ValidRequestSegment(req.scope.Project) ||
			(req.id != "" && !validLabel.MatchString(req.id)) {
			writeError(w, r, ErrInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		value, err := run(ctx, store, r, req)
		if err != nil {
			writeError(w, r, err, logger)
			return
		}
		if err := transport.WriteProjectData(w, r, status, value); err != nil {
			logger.Warn("local connector response write failed", plumelog.Fields{})
		}
	}
}

func writeError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	switch {
	case errors.Is(err, ErrInvalid):
		err = contract.NewErrorBuilder().Type(contract.TypeBadRequest).Message(ErrInvalid.Error()).Build()
	case errors.Is(err, ErrConflict):
		err = contract.NewErrorBuilder().Type(contract.TypeConflict).Message(ErrConflict.Error()).Build()
	case errors.Is(err, ErrMissing):
		err = contract.NewErrorBuilder().Type(contract.TypeNotFound).Message(ErrMissing.Error()).Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}

func list(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	after := values.Get("after")
	if err != nil || len(values) > 1 || (len(values) == 1 && (len(values["after"]) != 1 || !validLabel.MatchString(after))) {
		return nil, ErrInvalid
	}
	return store.List(ctx, req.token, req.scope, after)
}

func get(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	return store.Get(ctx, req.token, req.scope, req.id)
}

func register(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input Registration
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 2048}); err != nil {
		return nil, err
	}
	return store.Register(ctx, req.token, req.scope, input)
}

func revoke(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.Revoke(ctx, req.token, req.scope, req.id)
}

func binding(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	return store.Binding(ctx, req.token, req.scope, req.id)
}

func publish(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if req.token == "" {
		return nil, identity.ErrUnauthenticated
	}
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var report Report
	if err := contract.DecodeUniqueJSONRequest(r, &report, contract.JSONRequestOptions{MaxBytes: MaxReportBytes}); err != nil {
		return nil, err
	}
	return store.Publish(ctx, req.token, req.scope, req.id, report)
}

func OpenAPIHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	operationHints(hints, operation)
	recoveryLedgerHints(hints, operation)
	nativeProjectHints(hints, operation)
	composeProjectHistoryHints(hints, operation)
	projectLogHints(hints, operation)
	databaseCatalogHints(hints, operation, postgresCatalogSegment, "Postgres")
	databaseCatalogHints(hints, operation, mysqlCatalogSegment, "MySQL")
	containerMonitorHints(hints, operation)
	containerLogHints(hints, operation)
	websiteCertificatesHints(hints, operation)
	websiteTrafficHints(hints, operation)
	websiteTrafficRuleHints(hints, operation)
	hostThresholdRuleHints(hints, operation)
	firewallScanHints(hints, operation)
	siteIntegrityHints(hints, operation)
	siteMalwareHints(hints, operation)
	podmanPreflightHTTP().hints(hints, operation)
	dockerResourcePreflightHTTP().hints(hints, operation)
	containerLifecyclePreflightHTTP().hints(hints, operation)
	retirementPreflightHTTP().hints(hints, operation)
	nativeLNMPPreflightHTTP().hints(hints, operation)
	composeCatalogHTTP().hints(hints, operation)
	composeEditOpenAPI(hints)
	gatewayReleasePreflightHTTP().hints(hints, operation)
	firewallPreflightHTTP().hints(hints, operation)
	projectRuntimePreflightHTTP().hints(hints, operation)
	nativeLNMPPackagePreflightHTTP().hints(hints, operation)
	nativeLNMPDatabasePreflightHTTP().hints(hints, operation)
	nativeLNMPProvisionPreflightHTTP().hints(hints, operation)
	projectReleasePreflightHTTP().hints(hints, operation)
	certificatePreflightHTTP().hints(hints, operation)
	certificateACMEPreflightHTTP().hints(hints, operation)
	certificateSelfSignedPreflightHTTP().hints(hints, operation)
	pvcRecoveryPreflightHTTP().hints(hints, operation)
	pitrPreflightHTTP().hints(hints, operation)
	clickHousePreflightHTTP().hints(hints, operation)
	cacheAOFPreflightHTTP().hints(hints, operation)
	siteRecoveryPreflightHTTP().hints(hints, operation)
	workspaceReadHints(hints, operation)
	workspaceOperationHistoryHints(hints, operation)
	workspaceEditHints(hints, operation)
	workspaceRecycleHints(hints, operation)
	workspaceCopyHints(hints, operation)
	workspaceArchiveHints(hints, operation)
	workspaceUploadHints(hints, operation)
	workspaceUploadQuotaHints(hints, operation)
	set := func(method, route, id, status, description string, write bool) openapi.Op {
		op := operation(id, status, description, write)
		op.Responses["400"] = openapi.Response{Description: "Invalid connector request"}
		if route == connectorRoute || route == registryPolicyRoute || route == deliveryCatalogRoute || route == hostHistoryRoute || route == hostMetricHistoryRoute || route == diagnosticTimelineRoute {
			op.Responses["404"] = openapi.Response{Description: "Connector does not exist in this project"}
		}
		hints[method+" "+route] = op
		return op
	}
	op := set("GET", Route, "listLocalConnectors", "200", "Page of registered local connectors", false)
	op.Params = []openapi.Param{{Name: "after", In: "query", Schema: openapi.String, Description: "The next connector ID from the previous page"}}
	hints["GET "+Route] = op
	op = set("POST", Route, "registerLocalConnector", "201", "Register a project viewer service account as a connector", true)
	op.Body = transport.ServiceCatalogBody([]string{"id", "agent"}, false)
	hints["POST "+Route] = op
	op = set("GET", hostHistoryRoute, "readLocalHostHistory", "200", "Bounded minute history of site Linux host usage", false)
	op.Params = []openapi.Param{{Name: "resource", In: "query", Required: true, Schema: openapi.String},
		{Name: "window", In: "query", Required: true, Schema: openapi.String}}
	hints["GET "+hostHistoryRoute] = op
	op = set("GET", diagnosticTimelineRoute, "readLocalDiagnosticTimeline", "200", "Read connector-scoped diagnostic events, newest first", false)
	op.Params = []openapi.Param{
		{Name: "window", In: "query", Schema: openapi.String, Description: "1h, 24h (default), or 7d"},
		{Name: "source", In: "query", Schema: openapi.String, Description: "Filter to a diagnostic source"},
		{Name: "after", In: "query", Schema: openapi.String, Description: "Opaque continuation from the previous page"},
	}
	hints["GET "+diagnosticTimelineRoute] = op
	op = set("GET", hostMetricHistoryRoute, "readLocalHostMetricHistory", "200", "Read historical Linux load, swap, disk, network, filesystem or service metrics", false)
	op.Params = []openapi.Param{{Name: "resource", In: "query", Required: true, Schema: openapi.String},
		{Name: "window", In: "query", Required: true, Schema: openapi.String},
		{Name: "metric", In: "query", Required: true, Schema: openapi.String},
		{Name: "entity", In: "query", Schema: openapi.String}}
	hints["GET "+hostMetricHistoryRoute] = op
	set("GET", deliveryCatalogRoute, "readLocalDeliveryCatalog", "200", "Available site templates and last observed connector capabilities", false)
	set("GET", connectorRoute, "getLocalConnector", "200", "Connector status and latest complete resource snapshot", false)
	set("GET", registryPolicyRoute, "getLocalRegistrySettings", "200", "Registered site registry profiles and pause policy", false)
	op = set("PUT", registryPolicyRoute, "changeLocalRegistryPolicy", "200", "Pause or resume approved authenticated image pulls", true)
	op.Responses["409"] = openapi.Response{Description: "Registry snapshot or policy revision changed"}
	op.Body = registryPolicyBody()
	hints["PUT "+registryPolicyRoute] = op
	set("DELETE", connectorRoute, "revokeLocalConnector", "200", "Permanently revoke this connector binding", true)
	op = set("GET", observationRoute, "getLocalConnectorBinding", "200", "Current sequence and status for the bound local agent", false)
	op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	hints["GET "+observationRoute] = op
	op = set("PUT", observationRoute, "publishLocalConnectorObservation", "200", "Commit a complete local snapshot or a heartbeat", true)
	op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"sequence":  openapi.Integer,
			"resources": {Type: "array", Items: &openapi.Schema{Type: "object"}},
		}}},
	}}
	hints["PUT "+observationRoute] = op
}
