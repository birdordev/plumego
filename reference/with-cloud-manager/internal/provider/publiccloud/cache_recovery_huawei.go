package publiccloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

const huaweiCacheImportTag = "plumego-cmp-cache-import"
const huaweiCacheImportKind = "backupfile_import"
const huaweiCacheImportMethod = "full_amount_migration"

var huaweiCacheImportTaskID = regexp.MustCompile(`^(?:[0-9a-f]{32}|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})$`)

type huaweiCacheImportInstance struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Password     string `json:"password,omitempty"`
	ProxyMultiDB bool   `json:"proxy_multi_db,omitempty"`
}

type huaweiCacheImportBackup struct {
	Source string `json:"file_source"`
	ID     string `json:"backup_id"`
}

type huaweiCacheImportRequest struct {
	Name   string                    `json:"task_name"`
	Kind   string                    `json:"migration_type"`
	Method string                    `json:"migration_method"`
	Backup huaweiCacheImportBackup   `json:"backup_files"`
	Source huaweiCacheImportInstance `json:"source_instance"`
	Target huaweiCacheImportInstance `json:"target_instance"`
}

func (c *Client) checkHuaweiCacheRecoveryScope(scope provider.Scope, spec provider.CacheRecovery, token string) error {
	if scope.Provider != c.name || scope.RemoteIdentity != c.identity {
		return &provider.Failure{Kind: provider.Unauthorized}
	}
	if scope.Kind != provider.CacheInstance || !slices.Contains(c.profile.Regions, scope.Region) ||
		!spec.ValidFor(c.name) || !launchTokenPattern.MatchString(token) {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	return nil
}

func (c *Client) huaweiCacheImportEndpoint(region, suffix string) url.URL {
	return url.URL{Scheme: "https", Host: "dcs." + region + ".myhuaweicloud.com", Path: "/v2/" + c.profile.ProjectID + suffix}
}

func huaweiCacheImportName(scope provider.Scope, token string) string {
	return "cmp-import-" + sha([]byte(huaweiCacheImportTag + "\x00" + scope.RemoteIdentity + "\x00" + scope.Region + "\x00" + token))[:40]
}

func (c *Client) prepareHuaweiCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string) (func(context.Context) (provider.LaunchReceipt, error), error) {
	if err := c.checkHuaweiCacheRecoveryScope(scope, spec, token); err != nil {
		return nil, err
	}
	profile, ok := c.profile.HuaweiCacheRecoveryTargets[spec.DestinationID]
	if !c.profile.AllowHuaweiCacheRecovery || !ok || c.beforeWrite == nil || profile.CacheRecoveryPlacement != spec.CacheRecoveryPlacement || profile.Mode != spec.DestinationMode {
		return nil, &provider.Failure{Kind: provider.CreationBlocked}
	}
	source, target, err := c.readHuaweiCacheRecoveryPair(ctx, scope.Region, spec, profile)
	if err != nil {
		return nil, err
	}
	var sourceConfigAt time.Time
	if spec.DestinationMode == provider.HuaweiCacheProxy {
		sourceConfigAt, err = c.verifyHuaweiCacheProxyPair(ctx, scope.Region, spec)
		if err != nil {
			return nil, err
		}
	}
	if err := c.verifyHuaweiCacheRecoveryBackup(ctx, scope.Region, spec, target.Memory, sourceConfigAt); err != nil {
		return nil, err
	}
	if err := c.verifyHuaweiCacheRecoveryEmpty(ctx, scope.Region, target); err != nil {
		return nil, err
	}

	input := huaweiCacheImportRequest{
		Name: huaweiCacheImportName(scope, token), Kind: huaweiCacheImportKind, Method: huaweiCacheImportMethod,
		Backup: huaweiCacheImportBackup{Source: "backup_record", ID: spec.BackupID},
		Source: huaweiCacheImportInstance{ID: source.ID, Name: source.Name, ProxyMultiDB: spec.ProxyMultiDB},
		Target: huaweiCacheImportInstance{ID: target.ID, Name: target.Name, Password: profile.Password, ProxyMultiDB: spec.ProxyMultiDB},
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	endpoint := c.huaweiCacheImportEndpoint(scope.Region, "/migration-task")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Token", c.profile.IAMToken)
	return func(ctx context.Context) (provider.LaunchReceipt, error) {
		if err := c.beforeWrite(ctx); err != nil {
			return provider.LaunchReceipt{}, err
		}
		var result struct{ ID, Name, Status string }
		if err := c.request(req.WithContext(ctx), &result); err != nil {
			return provider.LaunchReceipt{}, err
		}
		if !huaweiCacheImportTaskID.MatchString(result.ID) || result.Status == "" || (result.Name != input.Name && result.Name != target.Name) {
			return provider.LaunchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		return provider.LaunchReceipt{RequestID: result.ID, ResourceID: target.ID}, nil
	}, nil
}

func (c *Client) observeHuaweiCacheRecovery(ctx context.Context, scope provider.Scope, spec provider.CacheRecovery, token string, receipt provider.LaunchReceipt) (provider.Object, error) {
	if err := c.checkHuaweiCacheRecoveryScope(scope, spec, token); err != nil {
		return provider.Object{}, err
	}
	profile, ok := c.profile.HuaweiCacheRecoveryTargets[spec.DestinationID]
	if !ok || profile.CacheRecoveryPlacement != spec.CacheRecoveryPlacement || profile.Mode != spec.DestinationMode ||
		(receipt.ResourceID != "" && receipt.ResourceID != spec.DestinationID) {
		return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	name := huaweiCacheImportName(scope, token)
	id, err := c.findHuaweiCacheImportTask(ctx, scope.Region, spec, name, receipt.RequestID)
	if err != nil || id == "" {
		return provider.Object{}, err
	}
	outcome, err := c.readHuaweiCacheImportOutcome(ctx, scope.Region, spec, name, id)
	if err != nil || outcome != provider.ActionSucceeded {
		return provider.Object{}, err
	}
	_, target, err := c.readHuaweiCacheRecoveryPair(ctx, scope.Region, spec, profile)
	if err == nil && spec.DestinationMode != "" {
		_, err = c.readHuaweiCacheClusterNodes(ctx, scope.Region, target)
	}
	if err == nil && spec.DestinationMode == provider.HuaweiCacheProxy {
		_, err = c.verifyHuaweiCacheProxyPair(ctx, scope.Region, spec)
	}
	if err != nil {
		if provider.IsFailure(err, provider.CreationBlocked) {
			return provider.Object{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		return provider.Object{}, err
	}
	return cacheObject(target.ID, target.Name, target.Status, provider.HuaweiDCS,
		strings.ToLower(target.Engine), target.Version, target.VPC, float64(target.Memory))
}
