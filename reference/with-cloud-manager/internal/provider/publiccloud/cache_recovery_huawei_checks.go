package publiccloud

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

type HuaweiCacheRecoveryTarget struct {
	provider.CacheRecoveryPlacement
	AllowedIP string `json:"allowed_ip"`
	Password  string `json:"password,omitempty"`
}

func (t HuaweiCacheRecoveryTarget) valid(write bool) bool {
	ip, err := netip.ParseAddr(t.AllowedIP)
	return t.ValidHuawei() && err == nil && ip.Is4() && ip.IsPrivate() &&
		((!write && t.Password == "") || validCacheRecoveryPassword(t.Password))
}

type huaweiCacheRecoveryInstance struct {
	ID         string   `json:"instance_id"`
	Project    string   `json:"project_id"`
	Version    string   `json:"engine_version"`
	VPC        string   `json:"vpc_id"`
	Subnet     string   `json:"subnet_id"`
	Memory     int64    `json:"max_memory"`
	DBCount    int      `json:"db_number"`
	Mode       string   `json:"cache_mode"`
	Product    string   `json:"product_type"`
	PublicIP   string   `json:"publicip_address"`
	PublicIPID string   `json:"publicip_id"`
	NoPassword string   `json:"no_password_access"`
	Public     bool     `json:"enable_publicip"`
	Zones      []string `json:"az_codes"`
	CreatedAt  string   `json:"created_at"`
	Features   struct {
		SSL *bool `json:"support_ssl"`
	}
	DNS struct {
		Public *bool `json:"support_public_resolve"`
	} `json:"domain_name_info"`
	Name, Status, Engine, IP string
	Tags                     []*tag
}

func (c *Client) readHuaweiCacheRecoveryInstance(ctx context.Context, region, id string) (huaweiCacheRecoveryInstance, error) {
	endpoint := c.huaweiCacheImportEndpoint(region, "/instances/"+id)
	var result huaweiCacheRecoveryInstance
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return result, err
	}
	if result.ID != id || (result.Project != "" && result.Project != c.profile.ProjectID) {
		return huaweiCacheRecoveryInstance{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return result, nil
}

func (c *Client) readHuaweiCacheRecoveryPair(ctx context.Context, region string, spec provider.CacheRecovery, profile HuaweiCacheRecoveryTarget) (huaweiCacheRecoveryInstance, huaweiCacheRecoveryInstance, error) {
	source, err := c.readHuaweiCacheRecoveryInstance(ctx, region, spec.SourceID)
	if err != nil {
		return source, huaweiCacheRecoveryInstance{}, err
	}
	target, err := c.readHuaweiCacheRecoveryInstance(ctx, region, spec.DestinationID)
	if err != nil {
		return source, target, err
	}
	ip, ipErr := netip.ParseAddr(target.IP)
	if !strings.EqualFold(source.Engine, "redis") || !strings.EqualFold(target.Engine, "redis") ||
		source.Status != "RUNNING" || target.Status != "RUNNING" ||
		source.Mode != "ha" || target.Mode != "ha" || target.Product != "generic" || source.Product != "generic" ||
		!provider.ValidCacheBackupSource(provider.HuaweiECS, source.VPC) || source.VPC == spec.VPC || target.Name != spec.Name ||
		target.VPC != spec.VPC || target.Subnet != spec.Subnet || len(target.Zones) != 1 || target.Zones[0] != spec.Zone ||
		huaweiImportVersion(source.Version) == 0 || huaweiImportVersion(target.Version) < huaweiImportVersion(source.Version) ||
		source.Memory <= 0 || target.Memory < source.Memory || source.DBCount <= 0 || target.DBCount < source.DBCount ||
		target.NoPassword != "false" || target.Public || target.PublicIP != "" || target.PublicIPID != "" ||
		target.DNS.Public == nil || *target.DNS.Public || ipErr != nil || !ip.Is4() || !ip.IsPrivate() ||
		!matchingTag(target.Tags, huaweiCacheImportTag, "isolated") {
		return source, target, &provider.Failure{Kind: provider.CreationBlocked}
	}
	if err := c.verifyHuaweiCacheRecoveryAccess(ctx, region, target, profile.AllowedIP); err != nil {
		return source, target, err
	}
	return source, target, nil
}

func huaweiImportVersion(value string) int {
	switch value {
	case "4.0":
		return 4
	case "5.0":
		return 5
	case "6.0":
		return 6
	case "7.0":
		return 7
	default:
		return 0
	}
}

func (c *Client) verifyHuaweiCacheRecoveryAccess(ctx context.Context, region string, target huaweiCacheRecoveryInstance, allowed string) error {
	blocked := &provider.Failure{Kind: provider.CreationBlocked}
	if target.Features.SSL == nil {
		return blocked
	}
	if *target.Features.SSL {
		endpoint := c.huaweiCacheImportEndpoint(region, "/instances/"+target.ID+"/ssl")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return err
		}
		req.Header.Set("X-Auth-Token", c.profile.IAMToken)
		var result struct{ Enabled *bool }
		status, err := c.requestStatus(req, &result, http.StatusNoContent)
		if err != nil {
			return err
		}
		if status != http.StatusNoContent && (result.Enabled == nil || *result.Enabled) {
			return blocked
		}
	}

	endpoint := c.huaweiCacheImportEndpoint(region, "/instance/"+target.ID+"/whitelist")
	var result struct {
		ID      string `json:"instance_id"`
		Enabled bool   `json:"enable_whitelist"`
		Groups  []struct {
			IPs []string `json:"ip_list"`
		} `json:"whitelist"`
	}
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return err
	}
	if result.ID != target.ID || !result.Enabled || len(result.Groups) != 1 || len(result.Groups[0].IPs) != 1 {
		return blocked
	}
	entry := result.Groups[0].IPs[0]
	if entry != allowed && entry != allowed+"/32" {
		return blocked
	}
	return nil
}

func (c *Client) huaweiCacheRecoveryEmpty(ctx context.Context, region, id, created string) (bool, error) {
	now := time.Now().UTC()
	window := now.Add(-3 * time.Minute)
	createdAt, err := time.Parse(time.RFC3339Nano, created)
	if err != nil || createdAt.Before(now.Add(-24*time.Hour)) || !createdAt.Before(now) {
		return false, nil
	}
	query := url.Values{"namespace": {"SYS.DCS"}, "metric_name": {"keys"}, "dim.0": {"dcs_instance_id," + id},
		"period": {"1"}, "filter": {"average"}, "from": {strconv.FormatInt(window.UnixMilli(), 10)}, "to": {strconv.FormatInt(now.UnixMilli(), 10)}}
	endpoint := url.URL{Scheme: "https", Host: "ces." + region + ".myhuaweicloud.com", Path: "/V1.0/" + c.profile.ProjectID + "/metric-data", RawQuery: query.Encode()}
	var result struct {
		Metric string `json:"metric_name"`
		Points []struct {
			Timestamp int64    `json:"timestamp"`
			Value     *float64 `json:"average"`
		} `json:"datapoints"`
	}
	if err := c.readHuawei(ctx, endpoint, &result); err != nil {
		return false, err
	}
	if result.Metric != "keys" || len(result.Points) > 4 {
		return false, &provider.Failure{Kind: provider.InvalidResponse}
	}
	if len(result.Points) < 2 {
		return false, nil
	}
	var newest, oldest int64
	for _, point := range result.Points {
		if point.Value == nil || *point.Value != 0 || point.Timestamp < window.UnixMilli() || point.Timestamp <= createdAt.UnixMilli() ||
			point.Timestamp > now.UnixMilli() {
			return false, nil
		}
		if oldest == 0 || point.Timestamp < oldest {
			oldest = point.Timestamp
		}
		newest = max(newest, point.Timestamp)
	}
	return newest-oldest >= (45*time.Second).Milliseconds() && newest >= now.Add(-2*time.Minute).UnixMilli(), nil
}
