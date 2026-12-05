package publiccloud

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

const bucketReplicationQuery = "replication"
const bucketReplicationAction = "GetReplicationConfiguration"

type replicationXMLText struct {
	Value    string     `xml:",chardata"`
	Children []xml.Name `xml:",any"`
}

func (c *Client) ReadBucketReplication(ctx context.Context, scope provider.Scope, id, region string) (provider.BucketReplication, error) {
	return readBucketSetting(ctx, c, scope, id, region, bucketReplicationQuery, bucketReplicationAction, c.getBucketReplication)
}

func (c *Client) ReadBucketReplicationBatch(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketReplication], error) {
	return readBucketSettingBatch(ctx, c, scope, targets, bucketReplicationQuery, bucketReplicationAction, c.getBucketReplication)
}

func (c *Client) getBucketReplication(req *http.Request) (provider.BucketReplication, error) {
	res, err := c.openObjectStorageXML(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
		return decodeBucketReplication(c.name, res.Body)
	case http.StatusNotFound:
		var response struct {
			XMLName xml.Name             `xml:"Error"`
			Codes   []replicationXMLText `xml:"Code"`
		}
		if err := decodeObjectStorageXML(res.Body, &response, 4096, false); err != nil {
			return "", err
		}
		missingCode := "NoSuchReplicationConfiguration"
		if c.name == provider.TencentCVM {
			missingCode = "ReplicationConfigurationNotFoundError"
		}
		if len(response.Codes) == 1 && len(response.Codes[0].Children) == 0 && response.Codes[0].Value == missingCode {
			return provider.BucketReplicationUnconfigured, nil
		}
	}
	return "", c.httpFailure(res)
}

func decodeBucketReplication(vendor string, source io.Reader) (provider.BucketReplication, error) {
	var response struct {
		XMLName xml.Name   `xml:"ReplicationConfiguration"`
		Text    string     `xml:",chardata"`
		Other   []xml.Name `xml:",any"`
		Role    []string   `xml:"Role"`
		Agency  []string   `xml:"Agency"`
		Rules   []struct {
			Status []replicationXMLText `xml:"Status"`
		} `xml:"Rule"`
	}
	if err := decodeObjectStorageXML(source, &response, 1<<20, false); err != nil {
		return "", err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(response.Rules) == 0 || len(response.Other) != 0 || strings.TrimSpace(response.Text) != "" {
		return "", invalid
	}
	state := provider.BucketReplicationInactive
	for _, rule := range response.Rules {
		if len(rule.Status) != 1 || len(rule.Status[0].Children) != 0 {
			return "", invalid
		}
		status := rule.Status[0].Value
		switch vendor {
		case provider.TencentCVM, provider.HuaweiECS:
			switch status {
			case "Enabled":
				state = provider.BucketReplicationActive
			case "Disabled":
			default:
				return "", invalid
			}
		case provider.AlibabaECS:
			switch status {
			case "doing":
				state = provider.BucketReplicationActive
			case "starting", "closing":
				if state == provider.BucketReplicationInactive {
					state = provider.BucketReplicationTransitioning
				}
			default:
				return "", invalid
			}
		default:
			return "", invalid
		}
	}
	return state, nil
}
