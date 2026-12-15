package localruntime

import (
	"context"
	"net/http"
	"net/url"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"
)

const nativeProjectsRoute = connectorRoute + "/native-projects"
const nativeProjectRoute = nativeProjectsRoute + "/:application"

func listNativeProjects(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	cursor, err := nativeProjectCursor(r, "after")
	if err != nil {
		return nil, err
	}
	return store.ListNativeProjects(ctx, req.token, req.scope, req.id, cursor)
}

func getNativeProject(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	name := router.Param(r, "application")
	cursor, err := nativeProjectCursor(r, "before")
	if err != nil || !validLabel.MatchString(name) {
		return nil, ErrInvalid
	}
	return store.GetNativeProject(ctx, req.token, req.scope, req.id, name, cursor)
}

func nativeProjectCursor(r *http.Request, key string) (string, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if r.ContentLength != 0 || err != nil ||
		(len(query) != 0 && (len(query) != 1 || len(query[key]) != 1 || !validLabel.MatchString(query.Get(key)))) {
		return "", ErrInvalid
	}
	return query.Get(key), nil
}

func nativeProjectHints(hints map[string]openapi.Op, makeOp func(string, string, string, bool) openapi.Op) {
	for _, route := range []struct{ path, id, description, query string }{
		{nativeProjectsRoute, "listLocalNativeProjects", "List configured native projects and projects with release history", "after"},
		{nativeProjectRoute, "readLocalNativeProject", "Read the site observation, lifecycle fallback and newest-first release history", "before"},
	} {
		op := makeOp(route.id, "200", route.description, false)
		op.Responses["400"] = openapi.Response{Description: "Invalid project name or cursor"}
		op.Responses["404"] = openapi.Response{Description: "Connector or native project does not exist"}
		op.Params = []openapi.Param{{Name: route.query, In: "query", Schema: openapi.String, Description: "Cursor from the previous page"}}
		hints["GET "+route.path] = op
	}
}
