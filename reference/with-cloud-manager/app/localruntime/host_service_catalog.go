package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider/redfish"
)

const siteServiceKind = "site-systemd"
const serviceNotDispatched = "service_not_dispatched"

type HostServiceControl struct {
	delivery.ServiceState
	Plans []OperationPlan `json:"plans"`
}

func (p OperationPlan) hostServiceBound() bool {
	return p.Kind == siteServiceKind && p.Resource != ""
}

func (p OperationPlan) validHostService() bool {
	uuid, found := strings.CutPrefix(p.Resource, "linux-host:")
	return found && redfish.ValidUUID(uuid) && uuid == strings.ToLower(uuid) && hostServiceName.MatchString(p.Source) &&
		strings.HasPrefix(p.Source, "plumego-site-") && validLabel.MatchString(p.Version) &&
		validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) &&
		(p.Action == "start" || p.Action == "stop" || p.Action == "restart" || delivery.ServiceStartupAction(p.Action)) &&
		p.Manifest == "" && p.Size == 0 &&
		p.Generation == "" && p.Origin == ""
}

func validHostServiceControls(items []HostServiceControl, resource string) bool {
	if len(items) > 16 {
		return false
	}
	units := make(map[string]struct{}, len(items))
	names := make(map[string]struct{}, len(items))
	for _, item := range items {
		_, duplicateUnit := units[item.Unit]
		_, duplicateName := names[item.Name+"/"+item.Version]
		if duplicateUnit || duplicateName || !validLabel.MatchString(item.Name) || !validLabel.MatchString(item.Version) ||
			!hostServiceName.MatchString(item.Unit) || !strings.HasPrefix(item.Unit, "plumego-site-") ||
			!validServiceState(item.Active) || !validLabel.MatchString(item.Detail) || item.Plans == nil || len(item.Plans) > 3 ||
			item.Startup != "" && item.Startup != "enabled" && item.Startup != "disabled" && item.Startup != "unsupported" {
			return false
		}
		units[item.Unit] = struct{}{}
		names[item.Name+"/"+item.Version] = struct{}{}
		actions := make(map[string]struct{}, len(item.Plans))
		for _, p := range item.Plans {
			_, duplicateAction := actions[p.Action]
			if duplicateAction || !p.hostServiceBound() || !p.valid() || p.Resource != resource ||
				p.Target != item.Name || p.Source != item.Unit || p.Version != item.Version || !hostServiceActionAvailable(item, p.Action) {
				return false
			}
			actions[p.Action] = struct{}{}
		}
	}
	return true
}

func hostServiceActionAvailable(item HostServiceControl, action string) bool {
	switch action {
	case "start":
		return item.Active == "inactive" || item.Active == "failed"
	case "stop":
		return item.Active == "active"
	case "restart":
		return item.Active == "active" && item.Detail == "running"
	default:
		return delivery.ServiceStartupAllowed(action, item.Startup)
	}
}

func collectHostServiceControls(ctx context.Context, profiles []string, resource string) ([]HostServiceControl, error) {
	controls := make([]HostServiceControl, 0, len(profiles))
	var failures error
	budget, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	for _, path := range profiles {
		call, cancel := context.WithTimeout(budget, time.Second)
		state, intents, err := delivery.PreviewService(call, path)
		cancel()
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		item := HostServiceControl{ServiceState: state, Plans: make([]OperationPlan, 0, len(intents))}
		for _, intent := range intents {
			item.Plans = append(item.Plans, OperationPlan{Kind: siteServiceKind, Target: intent.Name, Version: intent.Version,
				Action: intent.Action, SHA256: intent.SHA256, ArtifactSHA256: intent.ArtifactSHA256,
				BaselineSHA256: intent.BaselineSHA256, Resource: resource, Source: state.Unit})
		}
		controls = append(controls, item)
	}
	if !validHostServiceControls(controls, resource) {
		return []HostServiceControl{}, errors.Join(ErrConflict, failures)
	}
	sort.Slice(controls, func(i, j int) bool { return controls[i].Unit < controls[j].Unit })
	return controls, failures
}

func (p OperationPlan) snapshotBound() bool {
	return p.hostServiceBound() || p.Kind == hostProcessKind || p.Kind == hostMountKind || p.postgresAccessBound() || p.Kind == mysqlDatabaseCreateKind || p.Kind == mysqlDatabaseACLKind
}

func (p OperationPlan) postgresAccessBound() bool {
	return p.Kind == postgresRoleKind || p.Kind == postgresMembershipKind || p.Kind == postgresDatabaseACLKind
}

func checkSnapshotOperationCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	var resources []byte
	var serverTime time.Time
	err := tx.QueryRowContext(ctx, `SELECT resources, statement_timestamp() FROM cmp_local_connectors`+operationScope+
		` AND revoked_at IS NULL AND last_seen_at>statement_timestamp()-interval '90 seconds'
		AND observed_at>statement_timestamp()-interval '90 seconds' FOR UPDATE`, scope.Tenant, scope.Project, connector).Scan(&resources, &serverTime)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	var items []Resource
	if err := json.Unmarshal(resources, &items); err != nil {
		return err
	}
	for _, item := range items {
		if plan.Kind == mysqlDatabaseCreateKind || plan.Kind == mysqlDatabaseACLKind {
			if inventory := item.MySQLInventory; inventory != nil &&
				(slices.Contains(inventory.CreatePlans, plan) || slices.Contains(inventory.ACLPlans, plan)) {
				return nil
			}
			continue
		}
		if plan.postgresAccessBound() {
			if inventory := item.PostgresInventory; inventory != nil &&
				(slices.Contains(inventory.RolePlans, plan) || slices.Contains(inventory.MembershipPlans, plan) || slices.Contains(inventory.DatabaseACLPlans, plan)) {
				return nil
			}
			continue
		}
		if item.Kind != "linux-host" || item.ID != plan.Resource || item.Host == nil {
			continue
		}
		if plan.Kind == hostProcessKind && item.Host.Processes != nil {
			for _, process := range item.Host.Processes.Items {
				if process.Termination != nil && *process.Termination == plan {
					return nil
				}
			}
		}
		if plan.Kind == hostMountKind && item.Host.Storage != nil {
			if plan.Action == retireThinPool {
				intent, valid := parseThinPoolRetireManifest(plan.Manifest)
				if !valid {
					return ErrConflict
				}
				pool := item.Host.Storage.VolumeGroups[plan.Target].ThinPools[intent.Pool]
				if pool.Plan != nil && *pool.Plan == plan {
					return nil
				}
				continue
			}
			if plan.Action == createThinPool {
				intent, valid := parseThinPoolCreateManifest(plan.Manifest)
				if !valid {
					return ErrConflict
				}
				pool := item.Host.Storage.VolumeGroups[plan.Target].ThinPools[intent.Pool]
				if pool.Plan != nil && *pool.Plan == plan {
					return nil
				}
				continue
			}
			if plan.Action == growThinPool {
				intent, valid := parseThinPoolGrowthManifest(plan.Manifest)
				if !valid {
					return ErrConflict
				}
				pool := item.Host.Storage.VolumeGroups[plan.Target].ThinPools[intent.Pool]
				if pool.Plan != nil && *pool.Plan == plan {
					return nil
				}
				continue
			}
			if plan.Action == restoreThinCrossPool {
				intent, valid := parseCrossPoolRestoreManifest(plan.Manifest)
				if !valid {
					return ErrConflict
				}
				restore := item.Host.Storage.VolumeGroups[plan.Target].CrossPoolRestores[intent.Name]
				if restore.Plan != nil && *restore.Plan == plan {
					return nil
				}
				continue
			}
			if plan.Action == retireThinSnapshot {
				intent, valid := parseThinSnapshotRetireManifest(plan.Manifest)
				if !valid || serverTime.Before(intent.RetainUntil) {
					return ErrConflict
				}
				snapshot := item.Host.Storage.VolumeGroups[plan.Target].SnapshotRetention[intent.Name]
				if snapshot.Plan != nil && *snapshot.Plan == plan {
					return nil
				}
				continue
			}
			if plan.Action == createThinSnapshot || plan.Action == restoreThinSnapshot {
				intent, valid := parseThinSnapshotManifest(plan.Manifest)
				if !valid {
					return ErrConflict
				}
				snapshot := item.Host.Storage.VolumeGroups[plan.Target].ThinSnapshots[intent.Name]
				if snapshot.Plan != nil && *snapshot.Plan == plan {
					return nil
				}
				continue
			}
			if plan.Action == createThinVolume {
				intent, valid := parseThinVolumeManifest(plan.Manifest)
				if !valid {
					return ErrConflict
				}
				volume := item.Host.Storage.VolumeGroups[plan.Target].ThinVolumes[intent.Name]
				if volume.Plan != nil && *volume.Plan == plan {
					return nil
				}
				continue
			}
			if isVolumeGroupAction(plan.Action) {
				group := item.Host.Storage.VolumeGroups[plan.Target]
				if group.Plan != nil && *group.Plan == plan {
					return nil
				}
				continue
			}
			mount := item.Host.Storage.Mounts[plan.Target]
			if mount.Plan != nil && *mount.Plan == plan || mount.BootPlan != nil && *mount.BootPlan == plan ||
				mount.GrowthPlan != nil && *mount.GrowthPlan == plan ||
				mount.MembershipPlan != nil && *mount.MembershipPlan == plan {
				return nil
			}
		}
		for _, service := range item.Host.ServiceControls {
			for _, candidate := range service.Plans {
				if candidate == plan {
					return nil
				}
			}
		}
	}
	return ErrConflict
}
