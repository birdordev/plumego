package localruntime

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/birdordev/plumego/x/openapi"
)

const workspaceOperationHistoryRoute = workspaceRoot + "/operations"

func readWorkspaceOperationHistory(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.ContentLength != 0 || len(r.URL.RawQuery) > 8192 {
		return nil, ErrInvalid
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, ErrInvalid
	}
	for name, items := range values {
		if len(items) != 1 || items[0] == "" {
			return nil, ErrInvalid
		}
		switch name {
		case "workspace", "action", "status", "q", "after":
		default:
			return nil, ErrInvalid
		}
	}
	query := workspaceOperationHistoryQuery{Workspace: values.Get("workspace"), Action: values.Get("action"),
		Status: values.Get("status"), Search: values.Get("q"), After: values.Get("after")}
	if !validLabel.MatchString(query.Workspace) || !validWorkspaceHistoryAction(query.Action) ||
		query.Status != "" && !validLocalOperationStatus(query.Status) ||
		len(query.After) > 1024 || !utf8.ValidString(query.Search) || utf8.RuneCountInString(query.Search) > 512 ||
		strings.IndexFunc(query.Search, unicode.IsControl) >= 0 {
		return nil, ErrInvalid
	}
	return store.workspaceOperationHistory(ctx, req.token, req.scope, req.id, query)
}

func validWorkspaceHistoryAction(action string) bool {
	switch action {
	case "", "edit", "copy", "move", "archive", "extract", "trash", "restore", "upload":
		return true
	default:
		return false
	}
}

func workspaceOperationHistoryHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	op := operation("listLocalWorkspaceOperations", "200", "Search site workspace operations as a project administrator", false)
	op.Params = append(op.Params,
		openapi.Param{Name: "workspace", In: "query", Required: true, Schema: openapi.String, Description: "Registered workspace name"},
		openapi.Param{Name: "action", In: "query", Schema: openapi.String, Description: "Filter by workspace action"},
		openapi.Param{Name: "status", In: "query", Schema: openapi.String, Description: "Filter by operation status"},
		openapi.Param{Name: "q", In: "query", Schema: openapi.String, Description: "Literal substring of operation ID or file path"},
		openapi.Param{Name: "after", In: "query", Schema: openapi.String, Description: "Continuation for the same workspace and filters"})
	op.Responses["400"] = openapi.Response{Description: "Invalid filter or continuation"}
	op.Responses["403"] = openapi.Response{Description: "Project administrator permission required"}
	op.Responses["404"] = openapi.Response{Description: "Unknown connector"}
	hints["GET "+workspaceOperationHistoryRoute] = op
}
