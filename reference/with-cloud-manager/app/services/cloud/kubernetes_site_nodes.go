package cloud

import (
	"context"
	"database/sql"
	"path/filepath"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type SiteNodeProfile struct {
	CloudIdentity      string                            `json:"cloud_identity"`
	CredentialRevision int64                             `json:"credential_revision"`
	Token              string                            `json:"bearer_token"`
	TokenFile          string                            `json:"bearer_token_file,omitempty"`
	ServiceAccount     *kubernetes.ServiceAccountBinding `json:"service_account,omitempty"`
}

func prepareScheduledSiteNodes(ctx context.Context, db *sql.DB, task controller.Task, path string) (controller.Publish, error) {
	profile, err := loadScheduledKubernetesSite(ctx, db, task, path)
	if err != nil {
		return nil, err
	}
	if task.TargetID != profile.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	config, err := loadIndependentSiteReader(profile, profile.snapshotReader(controller.NodeScheduleKind).path)
	if err != nil {
		return nil, err
	}
	client, err := scheduledKubernetesSite(db, task, profile, config)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	return inventory.NewStore(db).PrepareClusterNodes(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
}

func loadIndependentSiteReader(profile KubernetesSiteProfile, path string) (kubernetes.Config, error) {
	if path == "" {
		return kubernetes.Config{}, &provider.Failure{Kind: provider.Unsupported}
	}
	if !filepath.IsAbs(path) {
		return kubernetes.Config{}, identity.ErrForbidden
	}
	var reader SiteNodeProfile
	if err := LoadPrivateProfile(path, &reader); err != nil {
		return kubernetes.Config{}, err
	}
	remote, valid := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	if !valid || reader.CloudIdentity != remote || reader.CredentialRevision != profile.CredentialRevision {
		return kubernetes.Config{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	base, err := profile.WithResolvedBearerToken()
	if err != nil {
		return kubernetes.Config{}, err
	}
	config, err := base.WithBearerCredential(reader.Token, reader.TokenFile, reader.ServiceAccount)
	if err != nil {
		return kubernetes.Config{}, err
	}
	if !base.IndependentBearerCredential(config) {
		return kubernetes.Config{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	return config, nil
}
