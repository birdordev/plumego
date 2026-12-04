package cloud

import (
	"context"
	"path/filepath"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func connectWorkloadRestarter(ctx context.Context, binding identity.CloudAccountBinding, path, region, cluster string, dispatch bool) (*kubernetes.WorkloadRestartClient, error) {
	paths, reader, err := loadWorkloadReaderProfile(ctx, binding, path, region, cluster)
	if err != nil {
		return nil, err
	}
	if !dispatch {
		return kubernetes.NewWorkloadRestartClient(reader.Config, nil)
	}
	writerPath := paths.restartWriter
	if writerPath == "" {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !filepath.IsAbs(writerPath) || writerPath == paths.reader || writerPath == paths.scaleWriter {
		return nil, identity.ErrForbidden
	}
	var writer ClusterWorkloadProfile
	if err := LoadPrivateProfile(writerPath, &writer); err != nil {
		return nil, err
	}
	writer.Config, err = writer.WithResolvedBearerToken()
	if err != nil {
		return nil, err
	}
	if writer.CloudIdentity != binding.RemoteIdentity || writer.CredentialRevision != binding.Revision ||
		!workloadWriteBindingMatches(reader.Config, writer.Config) {
		return nil, identity.ErrForbidden
	}
	return kubernetes.NewWorkloadRestartClient(reader.Config, &writer.Config)
}
