package governance

import (
	"context"
	"net/http"
	"strconv"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
)

const TenantOrganizationsRoute = "/v1/tenants/:tenant/organizations"
const TenantOrganizationRoute = TenantOrganizationsRoute + "/:organization"
const TenantProjectOrganizationRoute = TenantProjectsRoute + "/:project/organization"

func TenantOrganizationsHandler(store identity.TenantProjects, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, _ http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		after, limit, err := projectMemberPageParams(r.URL.RawQuery)
		if err != nil {
			return 0, nil, err
		}
		page, err := store.Organizations(ctx, token, scope.Tenant, after, limit)
		return http.StatusOK, page, err
	})
}

func TenantOrganizationHandler(store identity.TenantProjects, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		id := router.Param(r, "organization")
		if !models.ValidRequestSegment(id) || r.URL.RawQuery != "" {
			return 0, nil, identity.ErrTenantOrganizationInvalid
		}
		if r.Method == http.MethodPut {
			var input identity.TenantOrganizationInput
			revision, err := decodeOrganizationPut(r, &input)
			if err != nil {
				return 0, nil, err
			}
			unit, err := store.SetOrganization(ctx, token, scope.Tenant, id, revision, input)
			return organizationResponse(w, unit, unit.Revision, err)
		}
		unit, err := store.Organization(ctx, token, scope.Tenant, id)
		return organizationResponse(w, unit, unit.Revision, err)
	})
}

func TenantProjectOrganizationHandler(store identity.TenantProjects, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		if !models.ValidRequestSegment(scope.Project) || r.URL.RawQuery != "" {
			return 0, nil, identity.ErrTenantOrganizationInvalid
		}
		if r.Method == http.MethodPut {
			var input identity.ProjectOrganizationInput
			revision, err := decodeOrganizationPut(r, &input)
			if err != nil {
				return 0, nil, err
			}
			assignment, err := store.SetProjectOrganization(ctx, token, scope.Tenant, scope.Project, revision, input)
			return organizationResponse(w, assignment, assignment.Revision, err)
		}
		assignment, err := store.ProjectOrganization(ctx, token, scope.Tenant, scope.Project)
		return organizationResponse(w, assignment, assignment.Revision, err)
	})
}

func decodeOrganizationPut(r *http.Request, input any) (int64, error) {
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return 0, identity.ErrTenantOrganizationStale
	}
	return revision, contract.DecodeUniqueJSONRequest(r, input, contract.JSONRequestOptions{MaxBytes: ProjectMemberInputLimit})
}

func organizationResponse(w http.ResponseWriter, value any, revision int64, err error) (int, any, error) {
	if err == nil {
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(revision, 10)))
	}
	return http.StatusOK, value, err
}
