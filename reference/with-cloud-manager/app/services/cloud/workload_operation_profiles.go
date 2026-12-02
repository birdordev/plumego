package cloud

import (
	"context"
	"crypto/subtle"
	"path/filepath"
	"slices"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func loadWorkloadReaderProfile(ctx context.Context, binding identity.CloudAccountBinding, path, scope string) (PublicCloudProfile, ClusterWorkloadProfile, error) {
	var profile PublicCloudProfile
	var reader ClusterWorkloadProfile
	if err := ctx.Err(); err != nil {
		return profile, reader, err
	}
	switch binding.Provider {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
	default:
		return profile, reader, &provider.Failure{Kind: provider.Unsupported}
	}
	if binding.RemoteIdentity == "" || binding.CredentialRef == "" {
		return profile, reader, identity.ErrForbidden
	}
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return profile, reader, err
	}
	readerPath := profile.KubernetesWorkloads[scope]
	if profile.Ref != binding.CredentialRef || !filepath.IsAbs(readerPath) {
		return profile, reader, identity.ErrForbidden
	}
	if err := LoadPrivateProfile(readerPath, &reader); err != nil {
		return profile, reader, err
	}
	if reader.CloudIdentity != binding.RemoteIdentity || reader.CredentialRevision != binding.Revision {
		return profile, reader, identity.ErrForbidden
	}
	return profile, reader, nil
}

func workloadWriteBindingMatches(reader, writer kubernetes.Config) bool {
	if reader.Endpoint != writer.Endpoint || reader.CA != writer.CA ||
		reader.IdentityNamespace != writer.IdentityNamespace || reader.IdentityUID != writer.IdentityUID ||
		subtle.ConstantTimeCompare([]byte(reader.Token), []byte(writer.Token)) == 1 {
		return false
	}
	for _, namespace := range writer.Namespaces {
		if !slices.Contains(reader.Namespaces, namespace) {
			return false
		}
	}
	return true
}
