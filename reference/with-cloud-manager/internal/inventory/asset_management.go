package inventory

import (
	"context"
	"database/sql"
	"errors"
	"math"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const AssetManagementMigration = "0245_asset_management_modes"

var ErrManagementTakeoverRequired = errors.New("asset management takeover requires approval")

type AssetManagementTarget struct {
	Account, Region, ID string
	Kind                provider.Kind
}

type ManagementMode struct {
	Mode              string `json:"mode"`
	Revision          int64  `json:"revision,string"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

type ManagementModeInput struct {
	Mode              string `json:"mode"`
	OwnershipRevision int64  `json:"ownership_revision,string"`
}

func (s Store) AssetManagement(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget) (ManagementMode, error) {
	var result ManagementMode
	err := s.withAssetManagement(ctx, token, scope, target, false, func(tx *sql.Tx, _ identity.Scope, binding MutationTarget) error {
		var err error
		result, err = ReadAssetManagement(ctx, tx, binding.ScopeID, target.ID)
		result.OwnershipRevision = binding.OwnershipRevision
		return err
	})
	return result, err
}

func (s Store) SetAssetManagement(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget,
	expected int64, input ManagementModeInput) (ManagementMode, error) {
	if expected < 0 || input.OwnershipRevision < 1 || !validManagementMode(input.Mode) {
		return ManagementMode{}, identity.ErrAccountInvalid
	}
	var result ManagementMode
	err := s.withAssetManagement(ctx, token, scope, target, true, func(tx *sql.Tx, actor identity.Scope, binding MutationTarget) error {
		var err error
		result, err = ReadAssetManagement(ctx, tx, binding.ScopeID, target.ID)
		if err != nil {
			return err
		}
		result.OwnershipRevision = binding.OwnershipRevision
		if result.Revision != expected || result.OwnershipRevision != input.OwnershipRevision {
			return identity.ErrAccountStale
		}
		if result.Mode == input.Mode {
			return nil
		}
		if !result.AllowsWrite() && (ManagementMode{Mode: input.Mode}).AllowsWrite() {
			return ErrManagementTakeoverRequired
		}
		return writeAssetManagement(ctx, tx, actor, target, binding.ScopeID, input.Mode, "", &result)
	})
	return result, err
}

func (s Store) withAssetManagement(ctx context.Context, token string, scope identity.Scope, target AssetManagementTarget, write bool,
	work func(*sql.Tx, identity.Scope, MutationTarget) error) error {
	if !SupportsAssetKindManagement(target.Kind) || !validManagementLocation(target) {
		return identity.ErrAccountInvalid
	}
	options := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	authorize := authorizeAssetView
	if write {
		options, authorize = nil, identity.LockProjectAdmin
	}
	return dbutil.WithTransaction(ctx, s.db, options, func(tx *sql.Tx) error {
		actor, err := authorize(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		binding, err := resolveManagementTarget(ctx, tx, actor, target, write)
		if err != nil {
			return err
		}
		return work(tx, actor, binding)
	})
}

func validManagementLocation(target AssetManagementTarget) bool {
	return validRegionalAsset(target.Account, target.Region, target.ID) &&
		(target.Kind != provider.DNSZone || target.Region == provider.DNSGlobalScope) &&
		(target.Kind != provider.ObjectBucket || target.Region == provider.ObjectBucketGlobalScope)
}

func resolveManagementTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, target AssetManagementTarget, lock bool) (MutationTarget, error) {
	var binding MutationTarget
	var err error
	if target.Kind == provider.Snapshot {
		binding, err = resolveSnapshotManagement(ctx, tx, actor, target, lock)
	} else {
		binding, err = resolveMutation(ctx, tx, actor, target.Account, target.Region, target.ID, target.Kind, true, identity.View, lock)
	}
	if err == nil && !SupportsAssetManagement(binding.Provider) {
		err = identity.ErrAccountInvalid
	}
	return binding, err
}

func validManagementMode(mode string) bool {
	return mode == "observe" || mode == "platform" || mode == "external"
}

func ReadAssetManagement(ctx context.Context, tx *sql.Tx, scopeID int64, id string) (ManagementMode, error) {
	var result ManagementMode
	err := tx.QueryRowContext(ctx, `SELECT mode,revision FROM cmp_asset_management_modes
		WHERE (scope_id,external_id)=($1,$2)`, scopeID, id).Scan(&result.Mode, &result.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ManagementMode{Mode: "account"}, nil
	}
	return result, err
}

func (m ManagementMode) AllowsWrite() bool {
	return m.Mode == "account" || m.Mode == "platform"
}

func SupportsNetworkManagement(kind provider.Kind) bool {
	return assetManagementClass(kind) == "network"
}

func SupportsAssetKindManagement(kind provider.Kind) bool {
	return assetManagementClass(kind) != ""
}

func assetManagementClass(kind provider.Kind) string {
	switch kind {
	case provider.Volume:
		return "volume"
	case provider.Network, provider.Subnet, provider.SecurityGroup, provider.ElasticIP, provider.LoadBalancer, provider.DNSZone:
		return "network"
	case provider.DatabaseInstance, provider.CacheInstance, provider.ObjectBucket, provider.KubernetesCluster:
		return "service"
	case provider.Snapshot, provider.Image:
		return "artifact"
	default:
		return ""
	}
}

func writeAssetManagement(ctx context.Context, tx *sql.Tx, actor identity.Scope, target AssetManagementTarget, scopeID int64,
	mode, takeoverID string, result *ManagementMode) error {
	// 调用方已持有资产行锁，与操作受理和派发串行。
	var active bool
	var err error
	class := assetManagementClass(target.Kind)
	switch class {
	case "volume":
		active, err = activeVolumeWrites(ctx, tx, actor.Tenant, target, scopeID)
	case "network":
		active, err = activeNetworkWrites(ctx, tx, scopeID, target.ID)
	case "service":
		if target.Kind == provider.DatabaseInstance {
			active, err = DatabaseMutationActive(ctx, tx, scopeID, target.ID)
		} else {
			err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_instance_operations
				WHERE (scope_id,external_id)=($1,$2) AND status IN `+activeAssetWriteStatuses+`)`, scopeID, target.ID).Scan(&active)
		}
	case "artifact":
		active, err = activeArtifactWrites(ctx, tx, actor.Tenant, target, scopeID)
	default:
		return identity.ErrAccountInvalid
	}
	if err != nil {
		return err
	}
	if active || result.Revision == math.MaxInt64 {
		return identity.ErrAccountConflict
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO cmp_asset_management_modes AS current (scope_id,external_id,mode,takeover_request_id)
		VALUES ($1,$2,$3,NULLIF($4,'')) ON CONFLICT (scope_id,external_id) DO UPDATE
		SET mode=EXCLUDED.mode,revision=current.revision+1,takeover_request_id=EXCLUDED.takeover_request_id RETURNING mode,revision`,
		scopeID, target.ID, mode, takeoverID).Scan(&result.Mode, &result.Revision)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'ownership',$3,$4,$5,$6,$7,$8,$9,$10,statement_timestamp())`,
		actor.Tenant, actor.Project, "set-"+class+"-management", target.ID, target.Kind, target.Account, target.Region, actor.Principal, result.Mode, result.Revision)
	return err
}
