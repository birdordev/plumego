package cloud

import (
	"context"
	"path/filepath"
	"slices"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
	"with-cloud-manager/internal/provider/siteendpoint"
)

type workloadProfilePaths struct {
	reader, scaleWriter, restartWriter     string
	cronJobWriter, nodeWriter, drainWriter string
}

func loadWorkloadReaderProfile(ctx context.Context, binding identity.CloudAccountBinding, path, region, cluster string) (workloadProfilePaths, ClusterWorkloadProfile, error) {
	var paths workloadProfilePaths
	var reader ClusterWorkloadProfile
	if err := ctx.Err(); err != nil {
		return paths, reader, err
	}
	if !provider.SupportsWorkloadOperations(binding.Provider) {
		return paths, reader, &provider.Failure{Kind: provider.Unsupported}
	}
	if binding.RemoteIdentity == "" || binding.CredentialRef == "" {
		return paths, reader, identity.ErrForbidden
	}
	if binding.Provider == provider.KubernetesSite {
		return loadKubernetesSiteWorkloadReader(binding, path, region, cluster)
	}
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return paths, reader, err
	}
	scope := region + "/" + cluster
	paths = workloadProfilePaths{reader: profile.KubernetesWorkloads[scope], scaleWriter: profile.KubernetesWorkloadWriters[scope],
		restartWriter: profile.KubernetesRestartWriters[scope]}
	if !profile.MatchesCredential(binding.CredentialRef, binding.Revision) || !filepath.IsAbs(paths.reader) {
		return paths, reader, identity.ErrForbidden
	}
	if err := LoadPrivateProfile(paths.reader, &reader); err != nil {
		return paths, reader, err
	}
	if reader.CloudIdentity != binding.RemoteIdentity || reader.CredentialRevision != binding.Revision {
		return paths, reader, identity.ErrForbidden
	}
	var err error
	reader.Config, err = reader.WithResolvedBearerToken()
	return paths, reader, err
}

func loadKubernetesSiteWorkloadReader(binding identity.CloudAccountBinding, path, region, cluster string) (workloadProfilePaths, ClusterWorkloadProfile, error) {
	profile, err := loadKubernetesSiteProfile(path)
	if err != nil {
		return workloadProfilePaths{}, ClusterWorkloadProfile{}, err
	}
	remote, valid := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	if !valid || profile.Site != region || profile.IdentityUID != cluster || !profile.matches(binding, remote, false) {
		return workloadProfilePaths{}, ClusterWorkloadProfile{}, identity.ErrForbidden
	}
	paths := workloadProfilePaths{reader: path, scaleWriter: profile.ScaleWriter, restartWriter: profile.RestartWriter,
		cronJobWriter: profile.CronJobWriter, nodeWriter: profile.NodeWriter, drainWriter: profile.NodeDrainWriter}
	reader := ClusterWorkloadProfile{CloudIdentity: remote, CredentialRevision: profile.CredentialRevision, Config: profile.Config}
	return paths, reader, nil
}

func workloadWriteBindingMatches(reader, writer kubernetes.Config) bool {
	if reader.Endpoint != writer.Endpoint || reader.CA != writer.CA ||
		reader.IdentityNamespace != writer.IdentityNamespace || reader.IdentityUID != writer.IdentityUID ||
		!reader.IndependentBearerCredential(writer) {
		return false
	}
	readerNetworks, readErr := siteendpoint.Parse(reader.EndpointNetworks)
	writerNetworks, writeErr := siteendpoint.Parse(writer.EndpointNetworks)
	if readErr != nil || writeErr != nil || !slices.Equal(readerNetworks, writerNetworks) {
		return false
	}
	for _, namespace := range writer.Namespaces {
		if !slices.Contains(reader.Namespaces, namespace) {
			return false
		}
	}
	return true
}
