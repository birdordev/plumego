package localruntime

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

const Usage = "local-connectors {list TENANT PROJECT [AFTER],register TENANT PROJECT,get|revoke|publish TENANT PROJECT CONNECTOR,collect|watch TENANT PROJECT CONNECTOR PROFILE,request-operation TENANT PROJECT CONNECTOR,get-operation|review-operation TENANT PROJECT CONNECTOR OPERATION}"

func ValidCommand(args []string) bool {
	if len(args) < 3 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
		return false
	}
	switch args[0] {
	case "list":
		return len(args) == 3 || (len(args) == 4 && validLabel.MatchString(args[3]))
	case "register":
		return len(args) == 3
	case "get", "revoke", "publish", "request-operation":
		return len(args) == 4 && validLabel.MatchString(args[3])
	case "get-operation", "review-operation":
		return len(args) == 5 && validLabel.MatchString(args[3]) && validLabel.MatchString(args[4])
	case "collect", "watch":
		return len(args) == 5 && validLabel.MatchString(args[3]) && cleanAbsolute(args[4])
	default:
		return false
	}
}

func Run(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	if !ValidCommand(args) {
		return ErrInvalid
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	target := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]), "local-connectors")
	if args[0] == "collect" || args[0] == "watch" {
		return runAgent(ctx, args, target, output, transport)
	}
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}
	switch args[0] {
	case "list":
		if len(args) == 4 {
			target.RawQuery = url.Values{"after": {args[3]}}.Encode()
		}
	case "register":
		plan.Method, plan.Status, plan.InputLimit = http.MethodPost, http.StatusCreated, 2048
	case "get":
		plan.Target = target.JoinPath(args[3])
	case "revoke":
		plan.Target, plan.Method = target.JoinPath(args[3]), http.MethodDelete
	case "request-operation":
		plan.Target, plan.Method, plan.Status, plan.InputLimit = target.JoinPath(args[3], "operations"), http.MethodPost, http.StatusCreated, 4096
	case "get-operation":
		plan.Target = target.JoinPath(args[3], "operations", args[4])
	case "review-operation":
		plan.Target, plan.Method, plan.InputLimit = target.JoinPath(args[3], "operations", args[4], "review"), http.MethodPut, 4096
	case "publish":
		plan.Target, plan.Method, plan.InputLimit = target.JoinPath(args[3], "observation"), http.MethodPut, MaxReportBytes
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}
