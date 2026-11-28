package commands

import (
	"net/http"
	"net/url"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/governance"
	"with-cloud-manager/app/models"
)

func projectServiceAccountRequest(project *url.URL, command string, args []string, usage error) (projecthttp.Request, error) {
	plan := projecthttp.Request{Target: project.JoinPath("service-accounts"), Method: http.MethodGet, Status: http.StatusOK}
	switch command {
	case "service-accounts":
		return projectAccessPageRequest(plan, command, args, usage)
	case "service-account-create":
		if len(args) != 0 {
			return projecthttp.Request{}, usage
		}
		plan.Method, plan.Status, plan.InputLimit = http.MethodPost, http.StatusCreated, governance.ProjectMemberInputLimit
		return plan, nil
	}
	if len(args) == 0 || !models.ValidRequestSegment(args[0]) {
		return projecthttp.Request{}, usage
	}
	plan.Target = plan.Target.JoinPath(url.PathEscape(args[0]), "credentials")
	switch command {
	case "service-credentials":
		return projectAccessPageRequest(plan, command, args[1:], usage)
	case "service-credential-issue":
		if len(args) == 1 {
			plan.Method, plan.Status, plan.InputLimit = http.MethodPost, http.StatusCreated, governance.ProjectMemberInputLimit
			return plan, nil
		}
	case "service-credential-revoke":
		if len(args) == 2 && models.ValidRequestSegment(args[1]) {
			plan.Method = http.MethodDelete
			plan.Target = plan.Target.JoinPath(url.PathEscape(args[1]))
			return plan, nil
		}
	}
	return projecthttp.Request{}, usage
}
