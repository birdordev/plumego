package governance

import (
	"context"
	"net/http"
	"strconv"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"

	"with-cloud-manager/internal/identity"
)

const TenantProjectsRoute = "/v1/tenants/:tenant/projects"
const TenantAuditRoute = "/v1/tenants/:tenant/administration/audit"

func TenantProjectsHandler(store identity.TenantProjects, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, _ http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		if r.Method != http.MethodPost {
			after, limit, err := projectMemberPageParams(r.URL.RawQuery)
			if err != nil {
				return 0, nil, err
			}
			page, err := store.List(ctx, token, scope.Tenant, after, limit)
			return http.StatusOK, page, err
		}
		if r.URL.RawQuery != "" {
			return 0, nil, identity.ErrProjectMemberInvalid
		}
		var input identity.TenantProjectInput
		if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: ProjectMemberInputLimit}); err != nil {
			return 0, nil, err
		}
		receipt, err := store.Create(ctx, token, scope.Tenant, input)
		return http.StatusCreated, receipt, err
	})
}

func TenantAuditHandler(store identity.TenantProjects, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, _ http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		cursor, limit, err := projectMemberPageParams(r.URL.RawQuery)
		if err != nil {
			return 0, nil, err
		}
		var after int64
		if cursor != "" {
			after, err = strconv.ParseInt(cursor, 10, 64)
			if err != nil || after < 1 || strconv.FormatInt(after, 10) != cursor {
				return 0, nil, identity.ErrProjectMemberInvalid
			}
		}
		page, err := store.Audit(ctx, token, scope.Tenant, after, limit)
		return http.StatusOK, page, err
	})
}
