package consolehttp

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/nativeconsole"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type publicCloudConsoleProfile struct {
	cloud.PublicCloudProfile
	ProxyURLs map[string]string `json:"console_proxy_urls"`
}

func connectPublicCloudConsole(ctx context.Context, path string, session nativeconsole.Session, transport http.RoundTripper) (*url.URL, error) {
	binding := session.Binding
	profile, err := readPublicCloudConsoleProfile(path, binding, session.Region)
	if err != nil {
		return nil, err
	}
	client, err := publiccloud.Connect(ctx, binding.Provider, profile.Config, transport)
	if provider.IsFailure(err, provider.Unauthorized) {
		return nil, identity.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	if client.Identity() != binding.RemoteIdentity {
		return nil, identity.ErrForbidden
	}
	scope := provider.Scope{Provider: binding.Provider, RemoteIdentity: binding.RemoteIdentity, Region: session.Region, Kind: provider.Instance}
	return client.OpenNoVNC(ctx, scope, session.AssetID, profile.ProxyURLs[session.Region])
}

func readPublicCloudConsoleProfile(path string, binding identity.CloudAccountBinding, region string) (publicCloudConsoleProfile, error) {
	var profile publicCloudConsoleProfile
	if err := cloud.LoadPrivateProfile(path, &profile); err != nil {
		return publicCloudConsoleProfile{}, err
	}
	expected := profile.AccountID
	if binding.Provider == provider.HuaweiECS {
		expected += ":" + profile.ProjectID
	}
	if !profile.MatchesCredential(binding.CredentialRef, binding.Revision) || expected != binding.RemoteIdentity || !slices.Contains(profile.Regions, region) {
		return publicCloudConsoleProfile{}, identity.ErrForbidden
	}
	if _, err := publiccloud.ParseConsoleProxyURL(profile.ProxyURLs[region]); err != nil {
		return publicCloudConsoleProfile{}, nativeconsole.ErrUnsupported
	}
	return profile, nil
}
