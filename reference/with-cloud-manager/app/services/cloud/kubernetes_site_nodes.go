package cloud

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"path/filepath"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type SiteNodeProfile struct {
	CloudIdentity      string `json:"cloud_identity"`
	CredentialRevision int64  `json:"credential_revision"`
	Token              string `json:"bearer_token"`
}

func prepareScheduledSiteNodes(ctx context.Context, db *sql.DB, task controller.Task, path string) (controller.Publish, error) {
	profile, err := loadScheduledKubernetesSite(ctx, db, task, path)
	if err != nil {
		return nil, err
	}
	if task.TargetID != profile.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	config, err := loadSiteNodeReader(profile)
	if err != nil {
		return nil, err
	}
	client, err := kubernetes.NewSite(config, profile.Site, profile.Name)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	return inventory.NewStore(db).PrepareClusterNodes(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
}

func loadSiteNodeReader(profile KubernetesSiteProfile) (kubernetes.Config, error) {
	if profile.NodeReader == "" {
		return kubernetes.Config{}, &provider.Failure{Kind: provider.Unsupported}
	}
	if !filepath.IsAbs(profile.NodeReader) {
		return kubernetes.Config{}, identity.ErrForbidden
	}
	var reader SiteNodeProfile
	if err := LoadPrivateProfile(profile.NodeReader, &reader); err != nil {
		return kubernetes.Config{}, err
	}
	identity, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	if reader.CloudIdentity != identity || reader.CredentialRevision != profile.CredentialRevision ||
		subtle.ConstantTimeCompare([]byte(profile.Token), []byte(reader.Token)) == 1 {
		return kubernetes.Config{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	config := profile.Config
	config.Token = reader.Token
	return config, nil
}
