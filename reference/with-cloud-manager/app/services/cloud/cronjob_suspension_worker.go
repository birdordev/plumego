package cloud

import (
	"context"
	"path/filepath"
	"slices"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func connectCronJobSuspender(ctx context.Context, binding identity.CloudAccountBinding, path, region, cluster string,
	dispatch bool,
) (*kubernetes.CronJobSuspensionClient, error) {
	if binding.Provider != provider.KubernetesSite {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	paths, reader, err := loadWorkloadReaderProfile(ctx, binding, path, region, cluster)
	if err != nil {
		return nil, err
	}
	if !dispatch {
		return kubernetes.NewCronJobSuspensionClient(reader.Config, nil)
	}
	writerPath := paths.cronJobWriter
	if writerPath == "" {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	if !filepath.IsAbs(writerPath) || slices.Contains(paths.otherWritePaths(), filepath.Clean(writerPath)) {
		return nil, identity.ErrForbidden
	}
	var writer ClusterWorkloadProfile
	if err := LoadPrivateProfile(writerPath, &writer); err != nil {
		return nil, err
	}
	if writer.CloudIdentity != binding.RemoteIdentity || writer.CredentialRevision != binding.Revision {
		return nil, identity.ErrForbidden
	}
	resolved, err := writer.WithResolvedBearerToken()
	if err != nil {
		return nil, err
	}
	if !workloadWriteBindingMatches(reader.Config, resolved) {
		return nil, identity.ErrForbidden
	}
	return kubernetes.NewCronJobSuspensionClient(reader.Config, &kubernetes.CronJobSuspensionWriter{
		Token: resolved.Token, ServiceAccount: resolved.ServiceAccount, Namespaces: resolved.Namespaces,
	})
}

func (p workloadProfilePaths) otherWritePaths() []string {
	return []string{filepath.Clean(p.reader), filepath.Clean(p.scaleWriter), filepath.Clean(p.restartWriter),
		filepath.Clean(p.nodeWriter), filepath.Clean(p.drainWriter)}
}
