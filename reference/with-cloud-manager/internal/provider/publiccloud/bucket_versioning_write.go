package publiccloud

import (
	"context"
	"encoding/xml"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

func (c *Client) PrepareBucketVersioningChange(ctx context.Context, scope provider.Scope, change provider.BucketVersioningChange) (func(context.Context) (string, error), error) {
	if !c.profile.AllowBucketVersioningChanges || !change.Valid() {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	status := "Enabled"
	if change.Target == provider.BucketVersioningSuspended {
		status = "Suspended"
	}
	body, err := xml.Marshal(struct {
		XMLName xml.Name `xml:"VersioningConfiguration"`
		Status  string   `xml:"Status"`
	}{Status: status})
	if err != nil {
		return nil, err
	}
	read := func(req *http.Request) (provider.BucketVersioning, error) {
		current, err := c.getBucketVersioning(req)
		if err != nil || current != change.Current {
			return current, err
		}
		name, _, _ := strings.Cut(change.ID, "@")
		replication, err := c.bucketSettingRequest(req.Context(), http.MethodGet, name, change.Location,
			bucketReplicationQuery, bucketReplicationAction, nil)
		if err != nil {
			return "", err
		}
		state, err := c.getBucketReplication(replication)
		if err != nil {
			return "", err
		}
		// OBS 变更源桶版本控制前要求移除复制配置，停用规则也会保留配置。
		if state != provider.BucketReplicationUnconfigured && (state != provider.BucketReplicationInactive || c.name == provider.HuaweiECS) {
			if err := c.checkBucketIncarnation(req.Context(), scope, change.ID, change.Location); err != nil {
				return "", err
			}
			return "", &provider.Failure{Kind: provider.BucketReplicationProtected}
		}
		if change.Target == provider.BucketVersioningSuspended {
			retention, err := c.readBucketRetention(req.Context(), name, change.Location)
			if err != nil {
				return "", err
			}
			if retention.State != provider.BucketRetentionUnconfigured {
				if err := c.checkBucketIncarnation(req.Context(), scope, change.ID, change.Location); err != nil {
					return "", err
				}
				return "", &provider.Failure{Kind: provider.BucketRetentionProtected}
			}
		}
		return current, nil
	}
	return prepareBucketSetting(ctx, c, scope, change.ID, change.Location, change.Current, read,
		bucketVersioningQuery, bucketVersioningReadAction, "PutBucketVersioning", body, http.StatusOK)
}
