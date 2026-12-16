package localruntime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"
)

const containerSourcesRoute = "/v1/tenants/:tenant/projects/:project/container-monitor/sources"
const containerEngineRoute = connectorRoute + "/container-monitor/:engine"
const containerItemRoute = containerEngineRoute + "/containers/:uid"

func registerContainerMonitoring(app *core.App, store Store) error {
	wrap := func(run action) http.Handler { return handler(store, app.Logger(), http.StatusOK, run) }
	return errors.Join(
		app.Get(containerSourcesRoute, wrap(listContainerSources)),
		app.Get(containerEngineRoute+"/containers", wrap(listMonitoredContainers)),
		app.Get(containerItemRoute, wrap(readMonitoredContainer)),
		app.Get(containerItemRoute+"/events", wrap(readContainerEvents)),
		app.Get(containerEngineRoute+"/series", wrap(readContainerSeries)),
		app.Put(containerEngineRoute+"/observation", wrap(publishContainerObservation)),
		app.Get(containerThresholdRoute, wrap(listContainerThresholds)),
		app.Put(containerThresholdGroupRoute, wrap(putContainerThreshold)),
		app.Delete(containerThresholdGroupRoute, wrap(deleteContainerThreshold)),
	)
}

func containerRequest(r *http.Request, req request) (containerScope, error) {
	engine := router.Param(r, "engine")
	if !validLabel.MatchString(engine) {
		return containerScope{}, ErrInvalid
	}
	return containerScope{Scope: req.scope, connector: req.id, engine: engine}, nil
}

func containerQueryValues(r *http.Request, keys ...string) (url.Values, error) {
	if len(r.URL.RawQuery) > 2048 {
		return nil, ErrInvalid
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, ErrInvalid
	}
	for name, value := range values {
		found := false
		for _, key := range keys {
			found = found || name == key
		}
		if !found || len(value) != 1 || value[0] == "" {
			return nil, ErrInvalid
		}
	}
	return values, nil
}

func listContainerSources(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := containerQueryValues(r, "connector", "after")
	connector, after := values.Get("connector"), values.Get("after")
	first, next, _ := strings.Cut(after, "/")
	if err != nil || connector != "" && !validLabel.MatchString(connector) ||
		after != "" && (!validLabel.MatchString(first) || !validLabel.MatchString(next) || connector != "" && connector != first) {
		return nil, ErrInvalid
	}
	return store.containerSources(ctx, req.token, req.scope, connector, after)
}

func publishContainerObservation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	if err != nil || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var report ContainerReport
	if err := contract.DecodeUniqueJSONRequest(r, &report, contract.JSONRequestOptions{MaxBytes: maxContainerReport}); err != nil {
		return nil, err
	}
	return store.publishContainers(ctx, req.token, key, report)
}

func listMonitoredContainers(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	values, queryErr := containerQueryValues(r, "compose_project", "state", "q", "after", "uid")
	if err != nil || queryErr != nil {
		return nil, ErrInvalid
	}
	q := containerQuery{project: values.Get("compose_project"), state: values.Get("state"), name: values.Get("q"), after: values.Get("after"), uid: values.Get("uid")}
	if !validContainerProject(q.project) || q.name != "" && !validLabel.MatchString(q.name) ||
		q.after != "" && !validSHA(q.after) || q.uid != "" && !validSHA(q.uid) {
		return nil, ErrInvalid
	}
	switch q.state {
	case "", "running", "stopped", "unhealthy":
	default:
		return nil, ErrInvalid
	}
	return store.monitoredContainers(ctx, req.token, key, q)
}

func readMonitoredContainer(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	uid := router.Param(r, "uid")
	if err != nil || !validSHA(uid) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	return store.monitoredContainer(ctx, req.token, key, uid)
}

func readContainerEvents(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	uid := router.Param(r, "uid")
	if err != nil || !validSHA(uid) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	return store.containerEvents(ctx, req.token, key, uid)
}

func validContainerProject(project string) bool {
	return project == "" || project == "_standalone" || validLabel.MatchString(project)
}

func readContainerSeries(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	values, queryErr := containerQueryValues(r, "window", "uid", "compose_project")
	uid, project := values.Get("uid"), values.Get("compose_project")
	if err != nil || queryErr != nil || uid != "" && !validSHA(uid) || !validContainerProject(project) {
		return nil, ErrInvalid
	}
	seconds := map[string]int{"": 900, "15m": 900, "1h": 3600, "24h": 86400, "7d": 604800}[values.Get("window")]
	if seconds == 0 {
		return nil, ErrInvalid
	}
	return store.containerSeries(ctx, req.token, key, uid, project, seconds)
}

func containerMonitorHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	containerThresholdHints(hints, operation)
	for _, item := range []struct {
		method, path, id, description string
		query                         []string
	}{
		{"GET", containerSourcesRoute, "listContainerSources", "Registered container runtime monitoring sources", []string{"connector", "after"}},
		{"GET", containerEngineRoute + "/containers", "listMonitoredContainers", "Scoped runtime containers and usage", []string{"compose_project", "state", "q", "after", "uid"}},
		{"GET", containerItemRoute, "getMonitoredContainer", "Container by immutable ID", nil},
		{"GET", containerItemRoute + "/events", "listContainerEvents", "Normalized container transitions", nil},
		{"GET", containerEngineRoute + "/series", "getContainerSeries", "Bounded container usage history", []string{"window", "uid", "compose_project"}},
		{"PUT", containerEngineRoute + "/observation", "publishContainerObservation", "Report a scoped container runtime observation", nil},
	} {
		write := item.method == "PUT"
		op := operation(item.id, "200", item.description, write)
		if write {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
			op.Body = &openapi.RequestBody{Required: true,
				Description: "Provide at and identity. Set runtime to podman for Podman. A containerd source also provides runtime, colima and namespace. Omit containers on collection failure.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"at": {Type: "string", Format: "date-time"}, "identity": openapi.String, "runtime": openapi.String,
					"colima": openapi.String, "namespace": openapi.String, "logs": openapi.Boolean,
					"containers": {Type: "array", Items: &openapi.Schema{Type: "object"}},
				}}}},
			}
			op.Responses["409"] = openapi.Response{Description: "Report conflicts with the latest engine observation"}
		}
		op.Responses["400"] = openapi.Response{Description: "Invalid container monitor request"}
		op.Responses["404"] = openapi.Response{Description: "Container or engine not found in the project"}
		for _, name := range item.query {
			op.Params = append(op.Params, openapi.Param{Name: name, In: "query", Schema: openapi.String})
		}
		hints[item.method+" "+item.path] = op
	}
}
