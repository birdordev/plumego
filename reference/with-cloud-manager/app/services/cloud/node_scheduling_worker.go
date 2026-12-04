package cloud

import (
	"path/filepath"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type SiteNodeWriterProfile struct {
	SiteNodeProfile
	Nodes []string `json:"allowed_node_names"`
}

func connectNodeScheduler(binding identity.CloudAccountBinding, path, region, cluster string, dispatch bool) (*kubernetes.NodeSchedulingClient, error) {
	site, err := loadKubernetesSiteProfile(path)
	if err != nil {
		return nil, err
	}
	remote, ok := provider.KubernetesSiteIdentity(site.Site, site.IdentityUID)
	if !ok || site.Site != region || site.IdentityUID != cluster || !site.matches(binding, remote, false) {
		return nil, identity.ErrForbidden
	}
	reader, err := loadIndependentSiteReader(site, site.NodeReader)
	if err != nil {
		return nil, err
	}
	if !dispatch {
		return kubernetes.NewNodeSchedulingClient(reader, nil)
	}
	if site.NodeWriter == "" {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	writerPath := filepath.Clean(site.NodeWriter)
	if binding.Mode != "write_enabled" || !filepath.IsAbs(writerPath) || writerPath == filepath.Clean(site.NodeReader) ||
		writerPath == filepath.Clean(site.ScaleWriter) || writerPath == filepath.Clean(site.RestartWriter) {
		return nil, identity.ErrForbidden
	}
	var writer SiteNodeWriterProfile
	if err := LoadPrivateProfile(writerPath, &writer); err != nil {
		return nil, err
	}
	if writer.CloudIdentity != remote || writer.CredentialRevision != binding.Revision {
		return nil, identity.ErrForbidden
	}
	credential, err := site.WithBearerCredential(writer.Token, writer.TokenFile, writer.ServiceAccount)
	if err != nil {
		return nil, err
	}
	if !site.IndependentBearerCredential(credential) || !reader.IndependentBearerCredential(credential) {
		return nil, identity.ErrForbidden
	}
	return kubernetes.NewNodeSchedulingClient(reader, &kubernetes.NodeSchedulingWriter{
		Token: credential.Token, ServiceAccount: credential.ServiceAccount, Names: writer.Nodes,
	})
}
