package cloud

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
	"with-cloud-manager/internal/provider/publiccloud"
	"with-cloud-manager/internal/provider/redfish"
)

type WorkerConfig struct {
	PowerWitness  *PowerReceiptCapture
	ResizeWitness *ResizeReceiptCapture
	Profiles      string
	Mode          string
	Tenant        string
	Pool          string
}

func RunWorker(ctx context.Context, db *sql.DB, cfg WorkerConfig) error {
	store, err := ConfiguredOperationWorkerStore(db, cfg)
	if err != nil {
		return err
	}
	if err := checkWorkerSchema(ctx, db, cfg); err != nil {
		return err
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(cfg.Profiles, &profiles); err != nil {
		return err
	}
	if len(profiles) == 0 {
		return errors.New("worker needs a credential reference map")
	}
	store = store.WithDispatchRevision(models.CurrentBuildRevision()).WithSiteOperationReadBudget().WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		if binding.Provider == provider.Redfish {
			return connectRedfishPower(ctx, binding, profiles[binding.CredentialRef], beforeRead)
		}
		return ConnectPublicCloudOperatorWithReadBudget(ctx, binding, profiles[binding.CredentialRef], nil, beforeRead)
	})
	store = store.WithWorkloadRestarter(func(ctx context.Context, binding identity.CloudAccountBinding, region, cluster string, dispatch bool) (provider.WorkloadRestarter, error) {
		return connectWorkloadRestarter(ctx, binding, profiles[binding.CredentialRef], region, cluster, dispatch)
	})
	store = store.WithCronJobSuspender(func(ctx context.Context, binding identity.CloudAccountBinding, region, cluster string, dispatch bool) (provider.CronJobSuspender, error) {
		return connectCronJobSuspender(ctx, binding, profiles[binding.CredentialRef], region, cluster, dispatch)
	})
	store = store.WithNodeScheduler(func(_ context.Context, binding identity.CloudAccountBinding, region, cluster string, dispatch bool) (provider.NodeScheduler, error) {
		return connectNodeScheduler(binding, profiles[binding.CredentialRef], region, cluster, dispatch)
	})
	store = store.WithNodeDrainer(func(_ context.Context, binding identity.CloudAccountBinding, region, cluster string, dispatch bool) (provider.PodEvictor, error) {
		return connectNodeDrainer(binding, profiles[binding.CredentialRef], region, cluster, dispatch)
	})
	if err := store.RunWorkerWithWorkloadScale(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
		return ConnectOperator(ctx, binding, profiles[binding.CredentialRef])
	}, func(ctx context.Context, binding identity.CloudAccountBinding, region, cluster string, dispatch bool) (provider.WorkloadScaler, error) {
		return connectWorkloadScaler(ctx, binding, profiles[binding.CredentialRef], region, cluster, dispatch)
	}); err != nil {
		return errors.New("instance operation worker stopped")
	}
	return nil
}

func ConfiguredOperationWorkerStore(db *sql.DB, cfg WorkerConfig) (operations.Store, error) {
	if cfg.Tenant != "" && (!models.ValidRequestSegment(cfg.Tenant) || strings.TrimSpace(cfg.Tenant) != cfg.Tenant) {
		return operations.Store{}, errors.New("CLOUD_MANAGER_WORKER_TENANT must be a tenant ID")
	}
	store, err := operations.NewStore(db).WithTenantRotation().WithWorkerTenant(cfg.Tenant).WithWorkerPool(cfg.Pool)
	if err != nil {
		return operations.Store{}, errors.New("CLOUD_MANAGER_WORKER_POOL must be all, short or long")
	}
	switch cfg.Mode {
	case "", "dispatch":
		if cfg.ResizeWitness != nil {
			if cfg.PowerWitness != nil || cfg.Tenant != cfg.ResizeWitness.target.Tenant || cfg.Pool == "short" {
				return operations.Store{}, errors.New("resize capture requires its approved tenant and long or shared pool")
			}
			return store.WithInstanceOperationObserver(cfg.ResizeWitness.target.Operation, "resize-instance", cfg.ResizeWitness.ObserveOperation)
		}
		if cfg.PowerWitness != nil {
			if cfg.Tenant == "" || cfg.Tenant != cfg.PowerWitness.target.Tenant {
				return operations.Store{}, errors.New("receipt capture requires the approved worker tenant")
			}
			if cfg.Pool == "long" {
				return operations.Store{}, errors.New("receipt capture requires the short or shared worker pool")
			}
			return store.WithInstanceOperationObserver(cfg.PowerWitness.target.Operation, cfg.PowerWitness.target.Action, cfg.PowerWitness.ObserveOperation)
		}
		return store, nil
	case "observe-only":
		if cfg.PowerWitness != nil || cfg.ResizeWitness != nil {
			return operations.Store{}, errors.New("receipt capture requires a dispatch worker")
		}
		return store.WithObservationOnly(), nil
	default:
		return operations.Store{}, errors.New("CLOUD_MANAGER_WORKER_MODE must be dispatch or observe-only")
	}
}

func ConnectOperator(ctx context.Context, binding identity.CloudAccountBinding, path string) (provider.InstanceOperator, error) {
	switch binding.Provider {
	case awsec2.Name:
		var profile AWSProfile
		if err := LoadPrivateProfile(path, &profile); err != nil {
			return nil, err
		}
		if profile.Ref != binding.CredentialRef {
			return nil, identity.ErrForbidden
		}
		client, err := awsec2.Connect(ctx, profile.Config)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client, nil
	case openstack.Name:
		var profile OpenStackProfile
		if err := LoadPrivateProfile(path, &profile); err != nil {
			return nil, err
		}
		if profile.Ref != binding.CredentialRef {
			return nil, identity.ErrForbidden
		}
		client, err := openstack.Connect(ctx, profile.Config, nil)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client, nil
	case provider.Redfish:
		return connectRedfishPower(ctx, binding, path, nil)
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		return ConnectPublicCloudOperator(ctx, binding, path, nil)
	default:
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
}

func ConnectPublicCloudOperator(ctx context.Context, binding identity.CloudAccountBinding, path string, transport http.RoundTripper) (provider.InstanceOperator, error) {
	return ConnectPublicCloudOperatorWithReadBudget(ctx, binding, path, transport, nil)
}

func ConnectPublicCloudOperatorWithReadBudget(ctx context.Context, binding identity.CloudAccountBinding, path string, transport http.RoundTripper,
	beforeRead func(context.Context, bool) error,
) (provider.InstanceOperator, error) {
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	if !profile.MatchesCredential(binding.CredentialRef, binding.Revision) {
		return nil, identity.ErrForbidden
	}
	client, err := publiccloud.ConnectWithReadBudget(ctx, binding.Provider, profile.Config, transport, beforeRead)
	if provider.IsFailure(err, provider.Unauthorized) {
		return nil, identity.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	if client.Identity() != binding.RemoteIdentity {
		return nil, identity.ErrForbidden
	}
	return client.InstanceOperator(), nil
}

func connectRedfishPower(ctx context.Context, binding identity.CloudAccountBinding, path string, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
	var profile RedfishProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	if !profile.matches(binding, false) {
		return nil, identity.ErrForbidden
	}
	client, err := redfish.ConnectWithReadBudget(ctx, profile.Config, nil, beforeRead)
	if provider.IsFailure(err, provider.Unauthorized) {
		return nil, identity.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	return redfish.PowerOperator{Client: client}, nil
}
