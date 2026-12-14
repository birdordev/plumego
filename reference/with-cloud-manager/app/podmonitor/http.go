package podmonitor

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const Route = "/v1/tenants/:tenant/projects/:project/pod-monitor"
const ScopeRoute = Route + "/scopes"
const NamespaceRoute = Route + "/clusters/:cluster/namespaces/:namespace"
const PodsRoute = NamespaceRoute + "/pods"
const podRoute = PodsRoute + "/:uid"
const reportsRoute = NamespaceRoute + "/reports"

type request struct {
	token string
	scope identity.Scope
	key   Key
}

type action func(context.Context, *http.Request, request) (any, error)

func Register(app *core.App, store Store) error {
	wrap := func(status int, run action) http.Handler { return handler(app.Logger(), status, run) }
	return errors.Join(
		app.Get(ScopeRoute, wrap(http.StatusOK, store.listScopes)),
		app.Post(ScopeRoute, wrap(http.StatusCreated, store.bindScope)),
		app.Get(PodsRoute, wrap(http.StatusOK, store.listPods)),
		app.Get(podRoute, wrap(http.StatusOK, store.getPod)),
		app.Get(overviewRoute, wrap(http.StatusOK, store.overview)),
		app.Get(seriesRoute, wrap(http.StatusOK, store.series)),
		app.Put(usageRoute, wrap(http.StatusOK, store.putUsage)),
		app.Get(thresholdRoute, wrap(http.StatusOK, store.readThresholds)),
		app.Put(thresholdRoute+"/:condition", wrap(http.StatusOK, store.putThresholdRule)),
		app.Get(eventsRoute, wrap(http.StatusOK, store.readEvents)),
		app.Get(podEventsRoute, wrap(http.StatusOK, store.readEvents)),
		app.Put(eventsRoute, wrap(http.StatusOK, store.publishEvents)),
		app.Post(logRequestsRoute, wrap(http.StatusCreated, store.requestLog)),
		app.Get(logRequestsRoute+"/:log", wrap(http.StatusOK, store.getLog)),
		app.Post(logClaimRoute, wrap(http.StatusOK, store.claimLog)),
		app.Put(logResultRoute, wrap(http.StatusOK, store.putLog)),
		app.Post(reportsRoute, wrap(http.StatusOK, store.beginReport)),
		app.Put(reportsRoute, wrap(http.StatusOK, store.putReport)),
		app.Put(NamespaceRoute+"/delta", wrap(http.StatusOK, store.putDelta)),
	)
}

func handler(logger plumelog.StructuredLogger, status int, action action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		req := request{token: token, scope: identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")},
			key: Key{Cluster: router.Param(r, "cluster"), Namespace: router.Param(r, "namespace")}}
		if !models.ValidRequestSegment(req.scope.Tenant) || !models.ValidRequestSegment(req.scope.Project) ||
			(req.key.Cluster != "" || req.key.Namespace != "") && !req.key.Valid() {
			writeError(w, r, ErrInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result, err := action(ctx, r, req)
		if err != nil {
			writeError(w, r, err, logger)
			return
		}
		if err := transport.WriteProjectData(w, r, status, result); err != nil {
			logger.Warn("pod monitoring response write failed", plumelog.Fields{})
		}
	}
}

func writeError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	switch {
	case errors.Is(err, ErrHistoryBusy):
		err = contract.NewErrorBuilder().Type(contract.TypeRateLimited).Message(ErrHistoryBusy.Error()).Build()
	case errors.Is(err, ErrHistoryUnavailable):
		err = contract.NewErrorBuilder().Type(contract.TypeUnavailable).Message(ErrHistoryUnavailable.Error()).Build()
	case errors.Is(err, ErrInvalid):
		err = contract.NewErrorBuilder().Type(contract.TypeBadRequest).Message(ErrInvalid.Error()).Build()
	case errors.Is(err, ErrMissing):
		err = contract.NewErrorBuilder().Type(contract.TypeNotFound).Message(ErrMissing.Error()).Build()
	case errors.Is(err, ErrConflict):
		err = contract.NewErrorBuilder().Type(contract.TypeConflict).Message(ErrConflict.Error()).Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}

func (s Store) bindScope(ctx context.Context, r *http.Request, req request) (any, error) {
	var body Scope
	if err := decode(r, &body, 4096); err != nil {
		return nil, err
	}
	return s.Bind(ctx, req.token, req.scope, body)
}

func (s Store) listScopes(ctx context.Context, r *http.Request, req request) (any, error) {
	values, err := filters(r, "cluster", "namespace", "connector")
	key := Key{Cluster: values.Get("cluster"), Namespace: values.Get("namespace")}
	connector := values.Get("connector")
	if err != nil || (key.Cluster != "" || key.Namespace != "") && !key.Valid() || connector != "" && !provider.ValidWorkloadUID(connector) {
		return nil, ErrInvalid
	}
	return s.Scopes(ctx, req.token, req.scope, key.Cluster, key.Namespace, connector)
}

func (s Store) listPods(ctx context.Context, r *http.Request, req request) (any, error) {
	values, err := filters(r, "after", "q", "state", "node", "uid", "owner", "sort", "limit")
	q := Query{Key: req.key, After: values.Get("after"), Search: values.Get("q"), State: values.Get("state"), Node: values.Get("node"),
		UID: values.Get("uid"), Owner: values.Get("owner"), Sort: values.Get("sort"), Limit: 50}
	if err != nil || q.Node != "" && !provider.ValidWorkloadName(q.Node) || q.Owner != "" && !provider.ValidWorkloadUID(q.Owner) ||
		q.UID != "" && !provider.ValidWorkloadUID(q.UID) || len(q.Search) > 128 || containsControl(q.Search) {
		return nil, ErrInvalid
	}
	switch q.State {
	case "", "ready", "pending", "unhealthy", "completed", "terminating", "unknown":
	default:
		return nil, ErrInvalid
	}
	if raw := values.Get("limit"); raw != "" {
		q.Limit, err = strconv.Atoi(raw)
		if err != nil || q.Limit < 1 || q.Limit > 100 {
			return nil, ErrInvalid
		}
	}
	return s.Pods(ctx, req.token, req.scope, q)
}

func (s Store) getPod(ctx context.Context, r *http.Request, req request) (any, error) {
	uid := router.Param(r, "uid")
	if r.URL.RawQuery != "" || !provider.ValidWorkloadUID(uid) {
		return nil, ErrInvalid
	}
	return s.Pod(ctx, req.token, req.scope, req.key, uid)
}

func (s Store) beginReport(ctx context.Context, r *http.Request, req request) (any, error) {
	var body struct {
		ID string `json:"id"`
	}
	if err := decode(r, &body, 1024); err != nil {
		return nil, err
	}
	return s.Begin(ctx, req.token, req.scope, req.key, body.ID)
}

func (s Store) putReport(ctx context.Context, r *http.Request, req request) (any, error) {
	var body Batch
	if err := decode(r, &body, MaxBatchBytes); err != nil {
		return nil, err
	}
	return s.PutBatch(ctx, req.token, req.scope, req.key, body)
}

func (s Store) putThresholdRule(ctx context.Context, r *http.Request, req request) (any, error) {
	var input thresholdInput
	if err := decode(r, &input, 1024); err != nil {
		return nil, err
	}
	return s.saveThresholdRule(ctx, req, router.Param(r, "condition"), input)
}

func decode(r *http.Request, target any, maxBytes int64) error {
	if r.URL.RawQuery != "" {
		return ErrInvalid
	}
	return contract.DecodeUniqueJSONRequest(r, target, contract.JSONRequestOptions{MaxBytes: maxBytes})
}

func filters(r *http.Request, names ...string) (url.Values, error) {
	if len(r.URL.RawQuery) > 4096 {
		return nil, ErrInvalid
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, ErrInvalid
	}
	for name, value := range values {
		ok := false
		for _, allowed := range names {
			ok = ok || name == allowed
		}
		if !ok || len(value) != 1 {
			return nil, ErrInvalid
		}
	}
	return values, nil
}

func containsControl(value string) bool {
	for _, name := range value {
		if unicode.IsControl(name) {
			return true
		}
	}
	return false
}

func OpenAPIHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct {
		method, path, id, status, description string
		agent                                 bool
		query                                 []string
	}{
		{"GET", ScopeRoute, "listPodMonitorScopes", "200", "Authorized namespace monitoring scopes", false, []string{"cluster", "namespace", "connector"}},
		{"POST", ScopeRoute, "bindPodMonitorScope", "201", "Bind a namespace to a dedicated connector", false, nil},
		{"GET", PodsRoute, "listMonitoredPods", "200", "Page of pods in the latest complete namespace observation", false, []string{"after", "q", "state", "node", "uid", "owner", "sort", "limit"}},
		{"GET", podRoute, "getMonitoredPod", "200", "Pod by immutable UID in its namespace", false, nil},
		{"POST", reportsRoute, "beginPodMonitorReport", "200", "Reserve a new namespace observation generation", true, nil},
		{"GET", overviewRoute, "readPodMonitorOverview", "200", "Pod state and current measurement coverage", false, nil},
		{"GET", seriesRoute, "readPodMonitorSeries", "200", "Bounded namespace CPU and memory history", false, []string{"window", "metric", "pod"}},
		{"GET", eventsRoute, "readPodMonitorWarnings", "200", "Recent pod warnings in the namespace", false, nil},
		{"GET", podEventsRoute, "readPodMonitorEvents", "200", "Recent events for a pod UID", false, nil},
		{"PUT", eventsRoute, "publishPodMonitorEvents", "200", "Publish bounded normalized pod events", true, nil},
		{"POST", logRequestsRoute, "requestPodMonitorLog", "201", "Request a short-lived projected diagnostic log", false, nil},
		{"GET", logRequestsRoute + "/:log", "readPodMonitorLog", "200", "Read a short-lived diagnostic log result", false, nil},
		{"POST", logClaimRoute, "claimPodMonitorLog", "200", "Claim a bounded native diagnostic read", true, nil},
		{"PUT", logResultRoute, "recordPodMonitorLog", "200", "Deliver projected diagnostic log codes", true, nil},
		{"PUT", usageRoute, "publishPodMonitorUsage", "200", "Write bounded pod container observations", true, nil},
		{"GET", thresholdRoute, "listPodNamespaceThresholds", "200", "List configurable Pod thresholds for a namespace", false, nil},
		{"PUT", thresholdRoute + "/:condition", "savePodNamespaceThreshold", "200", "Save a revision-checked namespace count and duration threshold", false, nil},
		{"PUT", NamespaceRoute + "/delta", "applyPodMonitorDelta", "200", "Apply changes against the published observation cursor", true, nil},
		{"PUT", reportsRoute, "publishPodMonitorReport", "200", "Commit a sequential observation chunk", true, nil},
	} {
		op := operation(item.id, item.status, item.description, item.method != "GET")
		op.Responses["400"] = openapi.Response{Description: "Invalid monitoring request"}
		op.Responses["404"] = openapi.Response{Description: "Unknown monitoring scope or pod UID"}
		if item.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		for _, name := range item.query {
			op.Params = append(op.Params, openapi.Param{Name: name, In: "query", Schema: openapi.String})
		}
		if item.method != "GET" && item.path != logClaimRoute {
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object"}},
			}}
		}
		hints[item.method+" "+item.path] = op
	}
}
