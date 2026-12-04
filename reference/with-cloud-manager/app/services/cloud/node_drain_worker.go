package cloud

import (
	"path/filepath"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type SiteNodeDrainWriterProfile struct {
	SiteNodeProfile
	Nodes      []string `json:"allowed_node_names"`
	Namespaces []string `json:"allowed_namespaces"`
}

func connectNodeDrainer(binding identity.CloudAccountBinding, path, region, cluster string, dispatch bool) (*kubernetes.PodEvictionClient, error) {
	site, config, err := loadNodeDrainConfig(binding, path, region, cluster)
	if err != nil {
		return nil, err
	}
	if !dispatch {
		return kubernetes.NewPodEvictionClient(config, site.Site, nil)
	}
	if site.NodeDrainWriter == "" {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	writerPath := filepath.Clean(site.NodeDrainWriter)
	if binding.Mode != "write_enabled" || !filepath.IsAbs(writerPath) ||
		writerPath == filepath.Clean(site.NodeReader) || writerPath == filepath.Clean(site.NodeWriter) ||
		writerPath == filepath.Clean(site.ScaleWriter) || writerPath == filepath.Clean(site.RestartWriter) {
		return nil, identity.ErrForbidden
	}
	var writer SiteNodeDrainWriterProfile
	if err := LoadPrivateProfile(writerPath, &writer); err != nil {
		return nil, err
	}
	if writer.CloudIdentity != binding.RemoteIdentity || writer.CredentialRevision != binding.Revision {
		return nil, identity.ErrForbidden
	}
	credential, err := site.WithBearerCredential(writer.Token, writer.TokenFile, writer.ServiceAccount)
	if err != nil {
		return nil, err
	}
	if !site.IndependentBearerCredential(credential) || !config.IndependentBearerCredential(credential) {
		return nil, identity.ErrForbidden
	}
	return kubernetes.NewPodEvictionClient(config, site.Site,
		&kubernetes.PodEvictionWriter{Token: credential.Token, ServiceAccount: credential.ServiceAccount, Namespaces: writer.Namespaces, Nodes: writer.Nodes})
}
