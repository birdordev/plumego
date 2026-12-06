package assets

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const AssetsRoute = "/v1/tenants/:tenant/projects/:project/assets"
const LoadBalancerConfigurationRoute = AssetsRoute + "/load-balancers/:asset/configuration"
const DatabaseBackupsRoute = AssetsRoute + "/databases/:asset/backups"
const CacheBackupsRoute = AssetsRoute + "/caches/:asset/backups"
const DatabaseRestoreWindowsRoute = AssetsRoute + "/databases/:asset/restore-windows"
const DNSRecordsRoute = AssetsRoute + "/dns-zones/:asset/records"
const BucketVersioningRoute = AssetsRoute + "/object-buckets/:asset/versioning"
const BucketEncryptionRoute = AssetsRoute + "/object-buckets/:asset/encryption"
const BucketRetentionRoute = AssetsRoute + "/object-buckets/:asset/retention"
const BucketLifecycleRoute = AssetsRoute + "/object-buckets/:asset/lifecycle"
const BucketReplicationRoute = AssetsRoute + "/object-buckets/:asset/replication"
const BucketACLRoute = AssetsRoute + "/object-buckets/:asset/acl"
const BucketPublicAccessBlockRoute = AssetsRoute + "/object-buckets/:asset/public-access-block"

func BucketSettingHandler[T any](read func(context.Context, string, inventory.BucketSettingQuery) (T, error), logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(func(r *http.Request) (inventory.BucketSettingQuery, error) {
		if len(r.URL.RawQuery) > 8192 {
			return inventory.BucketSettingQuery{}, inventory.ErrInvalidQuery
		}
		values, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(values) != 1 || len(values["account"]) != 1 {
			return inventory.BucketSettingQuery{}, inventory.ErrInvalidQuery
		}
		return inventory.BucketSettingQuery{
			Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"),
			ID: router.Param(r, "asset"), Account: values.Get("account"),
		}, nil
	}, read, func(w http.ResponseWriter, r *http.Request, snapshot T) error {
		return contract.WriteResponse(w, r, http.StatusOK, snapshot, nil)
	}, logger)
}

func AssetHandler[T any](queryInventory func(context.Context, string, inventory.Query) (T, error), logger plumelog.StructuredLogger) http.Handler {
	return InventoryHandler(queryInventory, func(w http.ResponseWriter, r *http.Request, assets T) error {
		return contract.WriteResponse(w, r, http.StatusOK, assets, nil)
	}, false, logger)
}

func InventoryHandler[T any](queryInventory func(context.Context, string, inventory.Query) (T, error),
	write func(http.ResponseWriter, *http.Request, T) error, export bool, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(func(r *http.Request) (inventory.Query, error) { return assetQuery(r, export) }, queryInventory, write, logger)
}

func BackupSnapshotHandler[T any](read func(context.Context, string, inventory.BackupSnapshotQuery) (T, error), logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(backupSnapshotQuery, read,
		func(w http.ResponseWriter, r *http.Request, page T) error {
			return contract.WriteResponse(w, r, http.StatusOK, page, nil)
		}, logger)
}

func DatabaseRestoreWindowsHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(databaseRestoreWindowsQuery, store.ReadDatabaseRestoreWindows,
		func(w http.ResponseWriter, r *http.Request, snapshot inventory.DatabaseRestoreWindows) error {
			return contract.WriteResponse(w, r, http.StatusOK, snapshot, nil)
		}, logger)
}

func LoadBalancerConfigurationHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return ServeInventory(loadBalancerConfigurationQuery, store.ReadLoadBalancerConfiguration,
		func(w http.ResponseWriter, r *http.Request, result inventory.LoadBalancerConfiguration) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func ServeInventory[Q, T any](parse func(*http.Request) (Q, error), queryInventory func(context.Context, string, Q) (T, error),
	write func(http.ResponseWriter, *http.Request, T) error, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		reply := func(kind contract.ErrorType, message string) {
			if err := contract.WriteError(w, r, contract.NewErrorBuilder().Type(kind).Message(message).Build()); err != nil {
				logger.Warn("asset error response write failed", plumelog.Fields{})
			}
		}
		token, authenticated := transport.RequestCredential(r)
		if !authenticated {
			w.Header().Set("WWW-Authenticate", `Bearer realm="cloud-manager"`)
			reply(contract.TypeUnauthorized, "authentication required")
			return
		}
		query, err := parse(r)
		if err != nil {
			reply(contract.TypeBadRequest, "invalid asset query")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		assets, err := queryInventory(ctx, token, query)
		switch {
		case err == nil:
			if err := write(w, r, assets); err != nil {
				logger.Warn("asset response write failed", plumelog.Fields{})
			}
		case errors.Is(err, identity.ErrUnauthenticated):
			w.Header().Set("WWW-Authenticate", `Bearer realm="cloud-manager"`)
			reply(contract.TypeUnauthorized, "authentication required")
		case errors.Is(err, identity.ErrForbidden):
			reply(contract.TypeForbidden, "project access is unavailable")
		case errors.Is(err, inventory.ErrLoadBalancerConfigurationNotFound):
			reply(contract.TypeNotFound, "load balancer configuration is unavailable")
		case errors.Is(err, inventory.ErrClusterNodePoolsChanged):
			reply(contract.TypeConflict, "cluster node pool snapshot changed")
		case errors.Is(err, inventory.ErrClusterNamespacePoliciesChanged):
			reply(contract.TypeConflict, "cluster namespace policy snapshot changed")
		case errors.Is(err, inventory.ErrClusterNamespacePoliciesNotFound):
			reply(contract.TypeNotFound, "cluster namespace policies are unavailable")
		case errors.Is(err, inventory.ErrClusterWorkloadPoliciesChanged):
			reply(contract.TypeConflict, "cluster workload policy snapshot changed")
		case errors.Is(err, inventory.ErrClusterWorkloadPoliciesNotFound):
			reply(contract.TypeNotFound, "cluster workload policies are unavailable")
		case errors.Is(err, inventory.ErrClusterVolumeSnapshotsChanged):
			reply(contract.TypeConflict, "cluster volume snapshot inventory changed")
		case errors.Is(err, inventory.ErrClusterVolumeSnapshotsNotFound):
			reply(contract.TypeNotFound, "cluster volume snapshots are unavailable")
		case errors.Is(err, inventory.ErrClusterStorageClassesChanged):
			reply(contract.TypeConflict, "cluster storage class snapshot changed")
		case errors.Is(err, inventory.ErrClusterStorageClassesNotFound):
			reply(contract.TypeNotFound, "cluster storage classes are unavailable")
		case errors.Is(err, inventory.ErrClusterNetworkPoliciesChanged):
			reply(contract.TypeConflict, "cluster network policy snapshot changed")
		case errors.Is(err, inventory.ErrClusterNetworkPoliciesNotFound):
			reply(contract.TypeNotFound, "cluster network policies are unavailable")
		case errors.Is(err, inventory.ErrClusterIngressesChanged):
			reply(contract.TypeConflict, "cluster ingress snapshot changed")
		case errors.Is(err, inventory.ErrClusterIngressesNotFound):
			reply(contract.TypeNotFound, "cluster ingresses are unavailable")
		case errors.Is(err, inventory.ErrClusterServicesChanged):
			reply(contract.TypeConflict, "cluster service snapshot changed")
		case errors.Is(err, inventory.ErrClusterServicesNotFound):
			reply(contract.TypeNotFound, "cluster services are unavailable")
		case errors.Is(err, inventory.ErrClusterClaimsChanged):
			reply(contract.TypeConflict, "cluster storage snapshot changed")
		case errors.Is(err, inventory.ErrClusterClaimsNotFound):
			reply(contract.TypeNotFound, "cluster storage is unavailable")
		case errors.Is(err, inventory.ErrClusterNodesChanged):
			reply(contract.TypeConflict, "cluster node snapshot changed")
		case errors.Is(err, inventory.ErrClusterNodesNotFound):
			reply(contract.TypeNotFound, "cluster nodes are unavailable")
		case errors.Is(err, inventory.ErrClusterNodePoolsNotFound):
			reply(contract.TypeNotFound, "cluster node pools are unavailable")
		case errors.Is(err, inventory.ErrClusterWorkloadsChanged):
			reply(contract.TypeConflict, "cluster workload snapshot changed")
		case errors.Is(err, inventory.ErrClusterWorkloadsNotFound):
			reply(contract.TypeNotFound, "cluster workloads are unavailable")
		case errors.Is(err, inventory.ErrCacheBackupsChanged):
			reply(contract.TypeConflict, "cache backup snapshot changed")
		case errors.Is(err, inventory.ErrCacheBackupsNotFound):
			reply(contract.TypeNotFound, "cache backup snapshot is unavailable")
		case errors.Is(err, inventory.ErrDatabaseBackupsChanged):
			reply(contract.TypeConflict, "database backup snapshot changed")
		case errors.Is(err, inventory.ErrDatabaseBackupsNotFound):
			reply(contract.TypeNotFound, "database backup snapshot is unavailable")
		case errors.Is(err, inventory.ErrDatabaseRestoreWindowsNotFound):
			reply(contract.TypeNotFound, "database restore window snapshot is unavailable")
		case errors.Is(err, inventory.ErrDNSRecordsNotFound):
			reply(contract.TypeNotFound, "DNS zone records are unavailable")
		case errors.Is(err, inventory.ErrBucketSettingNotFound):
			reply(contract.TypeNotFound, "object bucket setting snapshot is unavailable")
		case errors.Is(err, inventory.ErrTagPolicyNotFound):
			reply(contract.TypeNotFound, "tag policy is unavailable")
		case errors.Is(err, inventory.ErrExportTooLarge):
			reply(contract.TypeInvalidRequest, "asset export exceeds 2000 rows; apply filters to narrow the export")
		case errors.Is(err, inventory.ErrInvalidQuery):
			reply(contract.TypeBadRequest, "invalid asset query")
		default:
			reply(contract.TypeUnavailable, "asset inventory is unavailable")
		}
	})
}

func loadBalancerConfigurationQuery(r *http.Request) (inventory.LoadBalancerConfigurationQuery, error) {
	if len(r.URL.RawQuery) > 8192 {
		return inventory.LoadBalancerConfigurationQuery{}, inventory.ErrInvalidQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(values) != 2 || len(values["account"]) != 1 || len(values["region"]) != 1 {
		return inventory.LoadBalancerConfigurationQuery{}, inventory.ErrInvalidQuery
	}
	return inventory.LoadBalancerConfigurationQuery{
		Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"), ID: router.Param(r, "asset"),
		Account: values.Get("account"), Region: values.Get("region"),
	}, nil
}

func assetQuery(r *http.Request, export bool) (inventory.Query, error) {
	if len(r.URL.RawQuery) > 8192 {
		return inventory.Query{}, inventory.ErrInvalidQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return inventory.Query{}, inventory.ErrInvalidQuery
	}
	return assetQueryValues(r, values, export)
}

func assetQueryValues(r *http.Request, values url.Values, export bool) (inventory.Query, error) {
	query := inventory.Query{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"), Limit: 50}
	var err error
	for key, entries := range values {
		if len(entries) != 1 {
			return inventory.Query{}, inventory.ErrInvalidQuery
		}
		switch key {
		case "account":
			query.Account = entries[0]
		case "region":
			query.Region = entries[0]
		case "kind":
			query.Kind = provider.Kind(entries[0])
		case "ownership":
			query.Ownership = entries[0]
		case "q":
			query.Search = entries[0]
		case "include_storage", "include_processors", "include_memory", "include_network", "include_firmware", "include_chassis_health", "include_chassis_temperature":
			if !export || (entries[0] != "true" && entries[0] != "false") {
				return inventory.Query{}, inventory.ErrInvalidQuery
			}
		case "cursor":
			if export {
				return inventory.Query{}, inventory.ErrInvalidQuery
			}
			query.Cursor = entries[0]
		case "limit":
			if export {
				return inventory.Query{}, inventory.ErrInvalidQuery
			}
			query.Limit, err = strconv.Atoi(entries[0])
			if err != nil {
				return inventory.Query{}, inventory.ErrInvalidQuery
			}
		default:
			return inventory.Query{}, inventory.ErrInvalidQuery
		}
	}
	if (values.Has("include_storage") || values.Has("include_processors") || values.Has("include_memory") || values.Has("include_network") || values.Has("include_firmware") ||
		values.Has("include_chassis_health") || values.Has("include_chassis_temperature")) && query.Kind != provider.BareMetal {
		return inventory.Query{}, inventory.ErrInvalidQuery
	}
	return query, nil
}
