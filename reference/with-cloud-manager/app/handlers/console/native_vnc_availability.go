package consolehttp

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/nativeconsole"
)

func (h nativeHTTP) availability(ctx context.Context, w http.ResponseWriter, r *http.Request, token string, scope identity.Scope) {
	if len(r.URL.RawQuery) > 2048 {
		writeNativeError(w, r, nativeconsole.ErrInvalid, h.logger)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 3 || len(query["account"]) != 1 || len(query["region"]) != 1 || len(query["asset_id"]) != 1 {
		writeNativeError(w, r, nativeconsole.ErrInvalid, h.logger)
		return
	}
	target, err := h.checkVNCRequest(ctx, token, scope, nativeconsole.Request{
		Account: query.Get("account"), Region: query.Get("region"), AssetID: query.Get("asset_id"),
	})
	h.ok(w, r, struct {
		OwnershipRevision int64 `json:"ownership_revision"`
	}{target.OwnershipRevision}, err)
}

func (h nativeHTTP) checkVNCRequest(ctx context.Context, token string, scope identity.Scope, req nativeconsole.Request) (nativeconsole.VNCTarget, error) {
	target, err := h.store.VNCRequestTarget(ctx, token, scope, req)
	if err == nil && h.cfg.nativeVNCCheck != nil {
		err = h.cfg.nativeVNCCheck(target.Binding, req.Region)
	}
	return target, err
}

func readOpenStackConsoleProfile(path string, binding identity.CloudAccountBinding) (cloud.OpenStackProfile, error) {
	var profile cloud.OpenStackProfile
	if err := cloud.LoadPrivateProfile(path, &profile); err != nil {
		return cloud.OpenStackProfile{}, err
	}
	if profile.Ref != binding.CredentialRef || profile.Site+":"+profile.Project != binding.RemoteIdentity {
		return cloud.OpenStackProfile{}, identity.ErrForbidden
	}
	proxy, err := projecthttp.BaseURL(profile.ConsoleProxyURL)
	if err != nil || proxy.Scheme != "https" || strings.Contains(proxy.Path, "..") {
		return cloud.OpenStackProfile{}, nativeconsole.ErrUnsupported
	}
	return profile, nil
}
