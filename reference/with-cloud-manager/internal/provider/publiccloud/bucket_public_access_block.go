package publiccloud

import (
	"context"
	"encoding/xml"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

const (
	bucketPublicAccessBlockQuery  = "publicAccessBlock"
	bucketPublicAccessBlockAction = "GetBucketPublicAccessBlock"
)

func (c *Client) ReadBucketPublicAccessBlock(ctx context.Context, scope provider.Scope, id, location string) (provider.BucketPublicAccessBlock, error) {
	if !provider.SupportsBucketPublicAccessBlock(c.name) {
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
	return readBucketSetting(ctx, c, scope, id, location, signedBucketSettingRead(c, bucketPublicAccessBlockQuery, bucketPublicAccessBlockAction, c.getBucketPublicAccessBlock))
}

func (c *Client) ReadBucketPublicAccessBlockBatch(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketPublicAccessBlock], error) {
	if !provider.SupportsBucketPublicAccessBlock(c.name) {
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
	return readBucketSettingBatch(ctx, c, scope, targets, signedBucketSettingRead(c, bucketPublicAccessBlockQuery, bucketPublicAccessBlockAction, c.getBucketPublicAccessBlock))
}

type bucketBlockSwitch struct {
	Value string     `xml:",chardata"`
	Other []xml.Name `xml:",any"`
}

func (c *Client) getBucketPublicAccessBlock(req *http.Request) (provider.BucketPublicAccessBlock, error) {
	res, err := c.openObjectStorageXML(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if c.name == provider.HuaweiECS && res.StatusCode == http.StatusMethodNotAllowed {
		return "", &provider.Failure{Kind: provider.Unsupported}
	}
	if res.StatusCode != http.StatusOK {
		return "", c.httpFailure(res)
	}
	var value struct {
		XMLName               xml.Name            `xml:"PublicAccessBlockConfiguration"`
		BlockPublicAccess     []bucketBlockSwitch `xml:"BlockPublicAccess"`
		BlockPublicAcls       []bucketBlockSwitch `xml:"BlockPublicAcls"`
		IgnorePublicAcls      []bucketBlockSwitch `xml:"IgnorePublicAcls"`
		BlockPublicPolicy     []bucketBlockSwitch `xml:"BlockPublicPolicy"`
		RestrictPublicBuckets []bucketBlockSwitch `xml:"RestrictPublicBuckets"`
		Other                 []xml.Name          `xml:",any"`
		Text                  string              `xml:",chardata"`
	}
	if err := decodeObjectStorageXML(res.Body, &value, 8<<10, false); err != nil {
		return "", err
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(value.Other) != 0 || strings.TrimSpace(value.Text) != "" {
		return "", invalid
	}
	fields := [][]bucketBlockSwitch{value.BlockPublicAcls, value.IgnorePublicAcls, value.BlockPublicPolicy, value.RestrictPublicBuckets}
	if c.name == provider.AlibabaECS {
		for _, field := range fields {
			if len(field) != 0 {
				return "", invalid
			}
		}
		fields = [][]bucketBlockSwitch{value.BlockPublicAccess}
	} else if len(value.BlockPublicAccess) != 0 {
		return "", invalid
	}
	enabled := 0
	for _, field := range fields {
		if len(field) != 1 || len(field[0].Other) != 0 {
			return "", invalid
		}
		switch strings.TrimSpace(field[0].Value) {
		case "true":
			enabled++
		case "false":
		default:
			return "", invalid
		}
	}
	switch enabled {
	case 0:
		return provider.BucketPublicAccessBlockDisabled, nil
	case len(fields):
		return provider.BucketPublicAccessBlockEnabled, nil
	default:
		return provider.BucketPublicAccessBlockPartial, nil
	}
}
