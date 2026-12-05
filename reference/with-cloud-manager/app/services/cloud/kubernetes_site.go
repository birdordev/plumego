package cloud

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const KubernetesSiteProfileEnv = "CLOUD_MANAGER_KUBERNETES_SITE_PROFILE"

type KubernetesSiteProfile struct {
	Ref                   string `json:"credential_ref"`
	CredentialRevision    int64  `json:"credential_revision"`
	Site                  string `json:"site"`
	Name                  string `json:"name,omitempty"`
	ScaleWriter           string `json:"scale_writer,omitempty"`
	RestartWriter         string `json:"restart_writer,omitempty"`
	CronJobWriter         string `json:"cronjob_writer,omitempty"`
	NodeReader            string `json:"node_reader,omitempty"`
	VolumeSnapshotReader  string `json:"volume_snapshot_reader,omitempty"`
	StorageClassReader    string `json:"storage_class_reader,omitempty"`
	StorageReader         string `json:"storage_reader,omitempty"`
	ServiceReader         string `json:"service_reader,omitempty"`
	IngressReader         string `json:"ingress_reader,omitempty"`
	NamespacePolicyReader string `json:"namespace_policy_reader,omitempty"`
	WorkloadPolicyReader  string `json:"workload_policy_reader,omitempty"`
	NetworkPolicyReader   string `json:"network_policy_reader,omitempty"`
	NodeWriter            string `json:"node_writer,omitempty"`
	NodeDrainReader       string `json:"node_drain_reader,omitempty"`
	NodeDrainWriter       string `json:"node_drain_writer,omitempty"`
	kubernetes.Config
}

func RunKubernetesSite(ctx context.Context, db *sql.DB, args []string, path string) error {
	profile, err := loadKubernetesSiteProfile(path)
	if err != nil {
		return err
	}
	if len(args) == 5 && (args[3] != profile.Site || args[4] != string(provider.KubernetesCluster)) {
		return inventory.ErrInvalidQuery
	}
	client, err := kubernetes.NewSite(profile.Config, profile.Site, profile.Name)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	return runInventoryCommand(ctx, db, args, provider.KubernetesSite, profile.Ref, func(ctx context.Context, connection inventoryConnection) (inventoryReader, error) {
		if !profile.matches(connection.binding, client.Identity(), len(args) == 3) {
			return nil, &provider.Failure{Kind: provider.Unauthorized}
		}
		client.SetReadBudget(connection.beforeRead(profile.Site, client.Identity()))
		if len(args) == 3 {
			scope := provider.Scope{Provider: provider.KubernetesSite, RemoteIdentity: client.Identity(), Region: profile.Site, Kind: provider.KubernetesCluster}
			if _, err := client.Discover(ctx, scope, ""); err != nil {
				return nil, err
			}
		}
		return client, nil
	})
}

func loadKubernetesSiteProfile(path string) (KubernetesSiteProfile, error) {
	var profile KubernetesSiteProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return KubernetesSiteProfile{}, err
	}
	config, err := profile.WithResolvedBearerToken()
	if err != nil {
		return KubernetesSiteProfile{}, err
	}
	profile.Config = config
	return profile, nil
}

func (p KubernetesSiteProfile) matches(binding identity.CloudAccountBinding, remoteIdentity string, verification bool) bool {
	revision := binding.Revision
	if verification && binding.Mode == "pending" {
		revision++
	}
	return binding.Provider == provider.KubernetesSite && p.Ref != "" && p.Ref == binding.CredentialRef &&
		p.CredentialRevision > 0 && p.CredentialRevision == revision &&
		(binding.RemoteIdentity == remoteIdentity || (verification && binding.Mode == "pending" && binding.RemoteIdentity == ""))
}

func connectScheduledKubernetesSite(ctx context.Context, db *sql.DB, task controller.Task, path string) (*kubernetes.Site, error) {
	profile, err := loadScheduledKubernetesSite(ctx, db, task, path)
	if err != nil {
		return nil, err
	}
	return scheduledKubernetesSite(db, task, profile, profile.Config)
}

func scheduledKubernetesSite(db *sql.DB, task controller.Task, profile KubernetesSiteProfile, config kubernetes.Config) (*kubernetes.Site, error) {
	budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
	return kubernetes.NewSiteWithReadBudget(config, profile.Site, profile.Name, budget.checkSession)
}

func loadScheduledKubernetesSite(ctx context.Context, db *sql.DB, task controller.Task, path string) (KubernetesSiteProfile, error) {
	profile, err := loadKubernetesSiteProfile(path)
	if err != nil {
		return KubernetesSiteProfile{}, err
	}
	binding, err := scheduledCloudBinding(ctx, db, task, profile.Ref)
	if err != nil {
		return KubernetesSiteProfile{}, err
	}
	remote, valid := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	if !valid || task.Key.Region != profile.Site || task.Key.Kind != provider.KubernetesCluster ||
		(task.TargetID != "" && task.TargetID != profile.IdentityUID) || !profile.matches(binding, remote, false) {
		return KubernetesSiteProfile{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	return profile, nil
}
