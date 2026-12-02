package cloud

import (
	"context"
	"path/filepath"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func connectWorkloadRestarter(ctx context.Context, binding identity.CloudAccountBinding, path, region, cluster string, dispatch bool) (*kubernetes.WorkloadRestartClient, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch binding.Provider {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
	default:
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	scope := region + "/" + cluster
	readerPath, writerPath := profile.KubernetesWorkloads[scope], profile.KubernetesRestartWriters[scope]
	if binding.RemoteIdentity == "" || binding.CredentialRef == "" || profile.Ref != binding.CredentialRef ||
		!filepath.IsAbs(readerPath) {
		return nil, identity.ErrForbidden
	}
	var reader, writer ClusterWorkloadProfile
	if err := LoadPrivateProfile(readerPath, &reader); err != nil {
		return nil, err
	}
	if reader.CloudIdentity != binding.RemoteIdentity || reader.CredentialRevision != binding.Revision {
		return nil, identity.ErrForbidden
	}
	if !dispatch {
		return kubernetes.NewWorkloadRestartClient(reader.Config, nil)
	}
	if writerPath == "" {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !filepath.IsAbs(writerPath) || readerPath == writerPath || writerPath == profile.KubernetesWorkloadWriters[scope] {
		return nil, identity.ErrForbidden
	}
	if err := LoadPrivateProfile(writerPath, &writer); err != nil {
		return nil, err
	}
	if writer.CloudIdentity != binding.RemoteIdentity || writer.CredentialRevision != binding.Revision ||
		!workloadScaleBindingMatches(reader.Config, writer.Config) {
		return nil, identity.ErrForbidden
	}
	return kubernetes.NewWorkloadRestartClient(reader.Config, &writer.Config)
}
