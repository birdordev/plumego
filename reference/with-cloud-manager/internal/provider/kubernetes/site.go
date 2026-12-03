package kubernetes

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"with-cloud-manager/internal/provider"
)

type Site struct {
	*Client
	site, name, identity string
}

func NewSite(config Config, site, name string) (*Site, error) {
	return NewSiteWithReadBudget(config, site, name, nil)
}

func NewSiteWithReadBudget(config Config, site, name string, beforeRead func(context.Context, bool) error) (*Site, error) {
	identity, ok := provider.KubernetesSiteIdentity(site, config.IdentityUID)
	if !ok || len(name) > 120 || strings.TrimSpace(name) != name || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, errors.New("invalid Kubernetes site coordinates")
	}
	client, err := NewClient(config)
	if err != nil {
		return nil, err
	}
	client.beforeRead = beforeRead
	if name == "" {
		name = site
	}
	return &Site{Client: client, site: site, name: name, identity: identity}, nil
}

func (s *Site) Identity() string { return s.identity }

func (s *Site) Discover(ctx context.Context, scope provider.Scope, cursor string) (provider.Page, error) {
	if scope.Provider != provider.KubernetesSite || scope.RemoteIdentity != s.Identity() || scope.Region != s.site {
		return provider.Page{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.KubernetesCluster || cursor != "" {
		return provider.Page{}, &provider.Failure{Kind: provider.Unsupported}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return provider.Page{}, err
	}
	version, err := s.readGitVersion(ctx)
	if err != nil {
		return provider.Page{}, err
	}
	if err := s.checkIdentity(ctx); err != nil {
		return provider.Page{}, err
	}
	return provider.Page{Objects: []provider.Object{{
		ID: s.config.IdentityUID, Name: s.name, Status: "available",
		Cluster: &provider.ClusterDetails{Product: provider.KubernetesSite, Type: "self-managed", Version: version},
	}}}, nil
}
