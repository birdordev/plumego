package commands

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/governance"
	"with-cloud-manager/app/models"
)

const tenantProjectUsage = `usage: cloud-manager tenant projects TENANT [--after PROJECT] [--limit COUNT]
       cloud-manager tenant project-create TENANT < project.json
       cloud-manager tenant organizations TENANT [--after ORGANIZATION] [--limit COUNT]
       cloud-manager tenant organization-get TENANT ORGANIZATION
       cloud-manager tenant organization-set TENANT ORGANIZATION REVISION < organization.json
       cloud-manager tenant project-organization-get TENANT PROJECT
       cloud-manager tenant project-organization-set TENANT PROJECT REVISION < assignment.json
       cloud-manager tenant audit TENANT [--after EVENT_ID] [--limit COUNT]`

func RunTenantClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(tenantProjectUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	tenant := base.JoinPath("v1", "tenants", url.PathEscape(args[1]))
	plan := projecthttp.Request{Target: tenant.JoinPath("projects"), Method: http.MethodGet, Status: http.StatusOK}
	switch args[0] {
	case "projects", "audit", "organizations":
		switch args[0] {
		case "audit":
			plan.Target = tenant.JoinPath("administration", "audit")
		case "organizations":
			plan.Target = tenant.JoinPath("organizations")
		}
		plan, err = projectAccessPageRequest(plan, args[0], args[2:], usage)
		if err != nil {
			return err
		}
	case "project-create":
		if len(args) != 2 {
			return usage
		}
		plan.Method, plan.Status, plan.InputLimit = http.MethodPost, http.StatusCreated, governance.ProjectMemberInputLimit
	case "organization-get", "organization-set", "project-organization-get", "project-organization-set":
		plan, err = tenantOrganizationRequest(tenant, plan, args[0], args[2:], usage)
		if err != nil {
			return err
		}
	default:
		return usage
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}

func tenantOrganizationRequest(tenant *url.URL, plan projecthttp.Request, command string, args []string, usage error) (projecthttp.Request, error) {
	if len(args) == 0 || !models.ValidRequestSegment(args[0]) {
		return projecthttp.Request{}, usage
	}
	id := url.PathEscape(args[0])
	plan.Target = tenant.JoinPath("organizations", id)
	if command == "project-organization-get" || command == "project-organization-set" {
		plan.Target = tenant.JoinPath("projects", id, "organization")
	}
	if command == "organization-get" || command == "project-organization-get" {
		if len(args) != 1 {
			return projecthttp.Request{}, usage
		}
		return plan, nil
	}
	if len(args) != 2 || (args[1] != "0" && !validTagRevision(args[1])) {
		return projecthttp.Request{}, usage
	}
	plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[1]), governance.ProjectMemberInputLimit
	return plan, nil
}
