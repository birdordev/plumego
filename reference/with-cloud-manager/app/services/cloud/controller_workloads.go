package cloud

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type ClusterWorkloadProfile struct {
	CloudIdentity      string `json:"cloud_identity"`
	CredentialRevision int64  `json:"credential_revision"`
	kubernetes.Config
}

func runClusterWorkloadRefresh(parent context.Context, db *sql.DB, args []string, cloud string, profile PublicCloudProfile) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	task := controller.Task{
		Key:      inventory.Key{Tenant: args[1], Account: args[2], Region: args[3], Kind: provider.KubernetesCluster},
		TargetID: args[4], Provider: cloud, CredentialRef: profile.Ref,
	}
	publish, err := prepareWorkloadRefresh(ctx, db, task, profile)
	if err != nil {
		return err
	}
	err = dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error { return publish(ctx, tx) })
	return inventoryCommandError(err)
}

func prepareScheduledWorkloads(ctx context.Context, db *sql.DB, task controller.Task, path string) (controller.Publish, error) {
	if task.Provider == provider.KubernetesSite {
		client, err := connectScheduledKubernetesSite(ctx, db, task, path)
		if err != nil {
			return nil, err
		}
		defer client.CloseIdleConnections()
		return prepareClusterWorkloadRead(ctx, inventory.NewStore(db), task, task.CredentialRevision, client.Client)
	}
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	return prepareWorkloadRefresh(ctx, db, task, profile)
}

func prepareWorkloadRefresh(ctx context.Context, db *sql.DB, task controller.Task, profile PublicCloudProfile) (controller.Publish, error) {
	switch task.Provider {
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
	default:
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	key := task.Key
	binding, err := identity.NewStore(db).CloudAccountBinding(ctx, key.Tenant, key.Account)
	if err != nil || (binding.Mode != "read_only" && binding.Mode != "write_enabled") ||
		binding.Provider != task.Provider || binding.RemoteIdentity == "" ||
		(task.CredentialRevision > 0 && binding.Revision != task.CredentialRevision) ||
		binding.CredentialRef != task.CredentialRef || !profile.MatchesCredential(binding.CredentialRef, binding.Revision) {
		return nil, errors.New("provider account or credential binding unavailable")
	}
	path := profile.KubernetesWorkloads[key.Region+"/"+task.TargetID]
	if !filepath.IsAbs(path) {
		return nil, errors.New("missing Kubernetes workload profile")
	}
	var workload ClusterWorkloadProfile
	if err := LoadPrivateProfile(path, &workload); err != nil {
		return nil, err
	}
	if workload.CloudIdentity != binding.RemoteIdentity || workload.CredentialRevision != binding.Revision {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	client, err := kubernetes.NewClient(workload.Config)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	if task.Lease.ID != 0 {
		budget := &scheduledReadBudget{store: controller.NewStore(db), task: task}
		client.SetReadBudget(budget.checkSession)
	} else {
		client.SetReadBudget(inventory.NewStore(db).ManualInventoryReadGuard(key, binding, inventory.Claim{}, key.Region, workload.CloudIdentity))
	}
	return prepareClusterWorkloadRead(ctx, inventory.NewStore(db), task, binding.Revision, client)
}

func prepareClusterWorkloadRead(ctx context.Context, store inventory.Store, task controller.Task, revision int64, client *kubernetes.Client) (controller.Publish, error) {
	if task.ScheduleKind == controller.WorkloadWatchScheduleKind {
		return store.PrepareClusterWorkloadWatch(ctx, task.Key, task.TargetID, revision, client.ObservationBinding(), client.ObserveWorkloads)
	}
	return store.PrepareClusterWorkloads(ctx, task.Key, task.TargetID, revision, client.ReadWorkloads)
}
