package publiccloud

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

const bucketLifecycleQuery = "lifecycle"
const bucketLifecycleAction = "GetLifecycleConfiguration"

func (c *Client) ReadBucketLifecycle(ctx context.Context, scope provider.Scope, id, region string) (provider.BucketLifecycle, error) {
	return readBucketSetting(ctx, c, scope, id, region, bucketLifecycleQuery, bucketLifecycleAction, c.getBucketLifecycle)
}

func (c *Client) ReadBucketLifecycleBatch(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketLifecycle], error) {
	return readBucketSettingBatch(ctx, c, scope, targets, bucketLifecycleQuery, bucketLifecycleAction, c.getBucketLifecycle)
}

func (c *Client) getBucketLifecycle(req *http.Request) (provider.BucketLifecycle, error) {
	res, err := c.openObjectStorageXML(req)
	if err != nil {
		return provider.BucketLifecycle{}, err
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
		return decodeBucketLifecycle(c.name, res.Body)
	case http.StatusNotFound:
		var response struct {
			XMLName xml.Name                  `xml:"Error"`
			Codes   []bucketLifecycleXMLField `xml:"Code"`
		}
		if err := decodeObjectStorageXML(res.Body, &response, 4096, false); err != nil {
			return provider.BucketLifecycle{}, err
		}
		missingCode := "NoSuchLifecycleConfiguration"
		if c.name == provider.AlibabaECS {
			missingCode = "NoSuchLifecycle"
		}
		if len(response.Codes) == 1 && len(response.Codes[0].Children) == 0 && response.Codes[0].Value == missingCode {
			return provider.BucketLifecycle{Status: provider.BucketLifecycleUnconfigured}, nil
		}
	}
	return provider.BucketLifecycle{}, c.httpFailure(res)
}

type bucketLifecycleXMLRule struct {
	Status  []bucketLifecycleXMLField  `xml:"Status"`
	Actions []bucketLifecycleXMLAction `xml:",any"`
	Text    string                     `xml:",chardata"`
}

func decodeBucketLifecycle(vendor string, source io.Reader) (provider.BucketLifecycle, error) {
	var config struct {
		XMLName xml.Name                 `xml:"LifecycleConfiguration"`
		Rules   []bucketLifecycleXMLRule `xml:"Rule"`
		Other   []xml.Name               `xml:",any"`
		Text    string                   `xml:",chardata"`
	}
	if err := decodeObjectStorageXML(source, &config, 1<<20, false); err != nil {
		return provider.BucketLifecycle{}, err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(config.Rules) == 0 || len(config.Rules) > provider.MaxBucketLifecycleRules || len(config.Other) != 0 || strings.TrimSpace(config.Text) != "" {
		return provider.BucketLifecycle{}, invalid
	}

	result := provider.BucketLifecycle{Status: provider.BucketLifecycleInactive}
	for _, rule := range config.Rules {
		if len(rule.Status) != 1 || len(rule.Status[0].Children) != 0 || strings.TrimSpace(rule.Text) != "" {
			return provider.BucketLifecycle{}, invalid
		}
		switch rule.Status[0].Value {
		case "Disabled":
			result.DisabledRules++
		case "Enabled":
			actions, valid := summarizeLifecycleRule(vendor, rule.Actions)
			if !valid {
				return provider.BucketLifecycle{}, invalid
			}
			result.EnabledRules++
			result.Status = provider.BucketLifecycleActive
			result.CurrentExpirationRules += actions.CurrentExpirationRules
			result.PreviousExpirationRules += actions.PreviousExpirationRules
			result.DeleteMarkerRules += actions.DeleteMarkerRules
			result.TransitionRules += actions.TransitionRules
			result.MultipartCleanupRules += actions.MultipartCleanupRules
		default:
			return provider.BucketLifecycle{}, invalid
		}
	}
	return result, nil
}
