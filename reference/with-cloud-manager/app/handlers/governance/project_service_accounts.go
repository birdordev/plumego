package governance

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
)

const ProjectServiceAccountsRoute = "/v1/tenants/:tenant/projects/:project/service-accounts"
const ProjectCredentialsRoute = ProjectServiceAccountsRoute + "/:principal/credentials"
const ProjectCredentialRoute = ProjectCredentialsRoute + "/:credential"

func ProjectServiceAccountsHandler(store identity.ProjectMembers, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		if r.Method != http.MethodPost {
			after, limit, err := projectMemberPageParams(r.URL.RawQuery)
			if err != nil {
				return 0, nil, err
			}
			page, err := store.ListServiceAccounts(ctx, token, scope, after, limit)
			return http.StatusOK, page, err
		}
		if r.URL.RawQuery != "" {
			return 0, nil, identity.ErrProjectMemberInvalid
		}
		var input identity.ProjectServiceAccountInput
		if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: ProjectMemberInputLimit}); err != nil {
			return 0, nil, err
		}
		member, err := store.CreateServiceAccount(ctx, token, scope, input)
		if err == nil {
			w.Header().Set("Location", "/v1/tenants/"+url.PathEscape(scope.Tenant)+
				"/projects/"+url.PathEscape(scope.Project)+"/members/"+url.PathEscape(member.Principal))
		}
		return http.StatusCreated, member, err
	})
}

func ProjectCredentialsHandler(store identity.ProjectMembers, logger plumelog.StructuredLogger) http.Handler {
	return administrationHandler(logger, func(ctx context.Context, _ http.ResponseWriter, r *http.Request, token string, scope identity.Scope) (int, any, error) {
		principal := router.Param(r, "principal")
		if !models.ValidRequestSegment(principal) {
			return 0, nil, identity.ErrProjectMemberInvalid
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			after, limit, err := projectMemberPageParams(r.URL.RawQuery)
			if err != nil {
				return 0, nil, err
			}
			page, err := store.ListServiceCredentials(ctx, token, scope, principal, after, limit)
			return http.StatusOK, page, err
		case http.MethodPost:
			if r.URL.RawQuery != "" {
				return 0, nil, identity.ErrProjectMemberInvalid
			}
			var input identity.ProjectCredentialInput
			if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: ProjectMemberInputLimit}); err != nil {
				return 0, nil, err
			}
			credential, err := store.IssueServiceCredential(ctx, token, scope, principal, input)
			return http.StatusCreated, credential, err
		default:
			if r.URL.RawQuery != "" {
				return 0, nil, identity.ErrProjectMemberInvalid
			}
			credential, err := store.RevokeServiceCredential(ctx, token, scope, principal, router.Param(r, "credential"))
			return http.StatusOK, credential, err
		}
	})
}

func administrationHandler(logger plumelog.StructuredLogger, serve func(context.Context, http.ResponseWriter, *http.Request, string, identity.Scope) (int, any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeProjectMemberError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		status, value, err := serve(ctx, w, r, token, scope)
		if err != nil {
			writeProjectMemberError(w, r, err, logger)
			return
		}
		switch status {
		case http.StatusOK:
			err = contract.WriteResponse(w, r, http.StatusOK, value, nil)
		case http.StatusCreated:
			err = contract.WriteResponse(w, r, http.StatusCreated, value, nil)
		default:
			writeProjectMemberError(w, r, contract.NewErrorBuilder().Type(contract.TypeInternal).Build(), logger)
			return
		}
		if err != nil {
			logger.Warn("Administration response write failed", plumelog.Fields{})
		}
	})
}
