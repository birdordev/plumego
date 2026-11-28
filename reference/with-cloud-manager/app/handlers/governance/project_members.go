package governance

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
)

const ProjectMembersRoute = "/v1/tenants/:tenant/projects/:project/members"
const ProjectMemberRoute = ProjectMembersRoute + "/:principal"
const ProjectMemberInputLimit = 1024

func ProjectMembersHandler(store identity.ProjectMembers, logger plumelog.StructuredLogger) http.Handler {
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
		principal := router.Param(r, "principal")
		if principal == "" {
			after, limit, err := projectMemberPageParams(r.URL.RawQuery)
			if err != nil {
				writeProjectMemberError(w, r, err, logger)
				return
			}
			page, err := store.List(ctx, token, scope, after, limit)
			if err != nil {
				writeProjectMemberError(w, r, err, logger)
				return
			}
			if err := contract.WriteResponse(w, r, http.StatusOK, page, nil); err != nil {
				logger.Warn("Project member list response write failed", plumelog.Fields{})
			}
			return
		}
		if !models.ValidRequestSegment(principal) || r.URL.RawQuery != "" {
			writeProjectMemberError(w, r, identity.ErrProjectMemberInvalid, logger)
			return
		}
		var member identity.ProjectMember
		var err error
		if r.Method == http.MethodPut {
			member, err = replaceProjectMember(ctx, r, store, token, scope, principal)
		} else {
			member, err = store.Get(ctx, token, scope, principal)
		}
		if err != nil {
			writeProjectMemberError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(member.Revision, 10)))
		if err := contract.WriteResponse(w, r, http.StatusOK, member, nil); err != nil {
			logger.Warn("Project member detail response write failed", plumelog.Fields{})
		}
	})
}

func replaceProjectMember(ctx context.Context, r *http.Request, store identity.ProjectMembers, token string, scope identity.Scope, principal string) (identity.ProjectMember, error) {
	revision, ok := transport.MinimumAccountRevision(r, 0)
	if !ok {
		return identity.ProjectMember{}, identity.ErrProjectMemberStale
	}
	var input identity.ProjectMemberInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: ProjectMemberInputLimit}); err != nil {
		return identity.ProjectMember{}, err
	}
	return store.Set(ctx, token, scope, principal, revision, input)
}

func projectMemberPageParams(raw string) (string, int, error) {
	if len(raw) > 2048 {
		return "", 0, identity.ErrProjectMemberInvalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return "", 0, identity.ErrProjectMemberInvalid
	}
	after, limit := "", 50
	for key, items := range values {
		if len(items) != 1 {
			return "", 0, identity.ErrProjectMemberInvalid
		}
		switch key {
		case "after":
			if !models.ValidRequestSegment(items[0]) {
				return "", 0, identity.ErrProjectMemberInvalid
			}
			after = items[0]
		case "limit":
			limit, err = strconv.Atoi(items[0])
			if err != nil || limit < 1 || limit > 100 {
				return "", 0, identity.ErrProjectMemberInvalid
			}
		default:
			return "", 0, identity.ErrProjectMemberInvalid
		}
	}
	return after, limit, nil
}

func writeProjectMemberError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	kind, message := contract.TypeUnavailable, "project member administration is unavailable"
	switch {
	case errors.Is(err, identity.ErrProjectMemberInvalid):
		kind, message = contract.TypeBadRequest, "invalid project member parameters"
	case errors.Is(err, identity.ErrProjectMemberMissing):
		kind, message = contract.TypeNotFound, "project member or principal not found"
	case errors.Is(err, identity.ErrProjectCredentialMissing):
		kind, message = contract.TypeNotFound, "project service credential not found"
	case errors.Is(err, identity.ErrProjectMemberStale):
		kind, message = contract.TypePreconditionFailed, "current project member ETag required"
	case errors.Is(err, identity.ErrLastProjectAdmin):
		kind, message = contract.TypeConflict, "project must retain an active administrator"
	case errors.Is(err, identity.ErrPrincipalInactive):
		kind, message = contract.TypeConflict, "principal is inactive"
	case errors.Is(err, identity.ErrTenantOrganizationInvalid):
		kind, message = contract.TypeBadRequest, "invalid organization parameters"
	case errors.Is(err, identity.ErrTenantOrganizationMissing):
		kind, message = contract.TypeNotFound, "organization or project not found in the tenant"
	case errors.Is(err, identity.ErrTenantOrganizationStale):
		kind, message = contract.TypePreconditionFailed, "current organization ETag required"
	case errors.Is(err, identity.ErrTenantOrganizationConflict):
		kind, message = contract.TypeConflict, "organization hierarchy or project assignment conflicts with current state"
	case errors.Is(err, identity.ErrTenantProjectConflict):
		kind, message = contract.TypeConflict, "project ID belongs to an existing project"
	case errors.Is(err, identity.ErrProjectServiceConflict):
		kind, message = contract.TypeConflict, "service account or credential conflicts with current state"
	default:
		if _, ok := contract.AsAPIError(err); ok || errors.Is(err, identity.ErrUnauthenticated) || errors.Is(err, identity.ErrForbidden) {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
	}
	transport.WriteAccountError(w, r, contract.NewErrorBuilder().Type(kind).Message(message).Build(), logger)
}
