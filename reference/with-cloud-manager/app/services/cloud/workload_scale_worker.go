package cloud

import (
	"context"
	"path/filepath"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type WorkloadScaleProfile struct {
	ClusterWorkloadProfile
	MaxReplicas      int  `json:"max_replicas"`
	AllowScaleToZero bool `json:"allow_scale_to_zero,omitempty"`
}

func connectWorkloadScaler(ctx context.Context, binding identity.CloudAccountBinding, path, region, cluster string, dispatch bool) (*kubernetes.ScaleClient, error) {
	paths, reader, err := loadWorkloadReaderProfile(ctx, binding, path, region, cluster)
	if err != nil {
		return nil, err
	}
	if !dispatch {
		return kubernetes.NewScaleClient(reader.Config, nil)
	}
	writerPath := paths.scaleWriter
	if writerPath == "" {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !filepath.IsAbs(writerPath) || writerPath == paths.reader {
		return nil, identity.ErrForbidden
	}
	var writer WorkloadScaleProfile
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
	return kubernetes.NewScaleClient(reader.Config, &kubernetes.ScaleWriterConfig{
		Config: writer.Config, MaxReplicas: writer.MaxReplicas, AllowScaleToZero: writer.AllowScaleToZero,
	})
}
