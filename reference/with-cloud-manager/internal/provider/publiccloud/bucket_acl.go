package publiccloud

import (
	"context"
	"encoding/xml"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
)

const bucketACLQuery = "acl"
const bucketACLAction = "GetBucketAcl"
const maxBucketACLXML = 256 << 10

type bucketACLGrant struct {
	Text     string `xml:",chardata"`
	Grantees []struct {
		Type         string     `xml:"type,attr"`
		IDs          []string   `xml:"ID"`
		URIs         []string   `xml:"URI"`
		Canned       []string   `xml:"Canned"`
		DisplayNames []string   `xml:"DisplayName"`
		Other        []xml.Name `xml:",any"`
	} `xml:"Grantee"`
	Permissions []string   `xml:"Permission"`
	Delivered   []bool     `xml:"Delivered"`
	Other       []xml.Name `xml:",any"`
}

func (c *Client) ReadBucketACL(ctx context.Context, scope provider.Scope, id, location string) (provider.BucketACL, error) {
	return readBucketSetting(ctx, c, scope, id, location, signedBucketSettingRead(c, bucketACLQuery, bucketACLAction, c.getBucketACL))
}

func (c *Client) ReadBucketACLBatch(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketACL], error) {
	return readBucketSettingBatch(ctx, c, scope, targets, signedBucketSettingRead(c, bucketACLQuery, bucketACLAction, c.getBucketACL))
}

func (c *Client) getBucketACL(req *http.Request) (provider.BucketACL, error) {
	res, err := c.openObjectStorageXML(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", c.httpFailure(res)
	}
	var value struct {
		XMLName xml.Name `xml:"AccessControlPolicy"`
		Owners  []struct {
			IDs []string `xml:"ID"`
		} `xml:"Owner"`
		Lists []struct {
			Grants []bucketACLGrant `xml:"Grant"`
			Other  []xml.Name       `xml:",any"`
			Text   string           `xml:",chardata"`
		} `xml:"AccessControlList"`
	}
	if err := decodeObjectStorageXML(res.Body, &value, maxBucketACLXML, false); err != nil {
		return "", err
	}
	if len(value.Owners) != 1 || len(value.Owners[0].IDs) != 1 || len(value.Lists) != 1 ||
		len(value.Lists[0].Other) != 0 || strings.TrimSpace(value.Lists[0].Text) != "" {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	if value.Owners[0].IDs[0] != c.bucketOwnerID() {
		return "", &provider.Failure{Kind: provider.Unauthorized}
	}
	return classifyBucketACL(c.name, value.Lists[0].Grants)
}

func classifyBucketACL(vendor string, grants []bucketACLGrant) (provider.BucketACL, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if vendor == provider.AlibabaECS {
		if len(grants) != 1 || len(grants[0].Grantees) != 0 || len(grants[0].Permissions) != 0 ||
			len(grants[0].Delivered) != 0 || len(grants[0].Other) != 0 {
			return "", invalid
		}
		switch strings.TrimSpace(grants[0].Text) {
		case "private":
			return provider.BucketACLRestricted, nil
		case "public-read":
			return provider.BucketACLRead, nil
		case "public-read-write":
			return provider.BucketACLWrite, nil
		}
		return "", invalid
	}
	if vendor != provider.TencentCVM && vendor != provider.HuaweiECS {
		return "", invalid
	}
	state := provider.BucketACLRestricted
	for _, grant := range grants {
		if len(grant.Grantees) != 1 || len(grant.Permissions) != 1 || len(grant.Other) != 0 ||
			len(grant.Delivered) > 1 || strings.TrimSpace(grant.Text) != "" {
			return "", invalid
		}
		public, known := grant.publicPrincipal(vendor)
		strength, permission := bucketACLPermission(grant.Permissions[0])
		if !known || !permission {
			return "", invalid
		}
		if public && (state == provider.BucketACLRestricted || strength == provider.BucketACLAdmin ||
			(state == provider.BucketACLRead && strength == provider.BucketACLWrite)) {
			state = strength
		}
	}
	return state, nil
}

func (g bucketACLGrant) publicPrincipal(vendor string) (public, known bool) {
	who := g.Grantees[0]
	if len(who.Other) != 0 {
		return false, false
	}
	switch vendor {
	case provider.TencentCVM:
		switch who.Type {
		case "Group":
			if len(who.IDs) == 0 && len(who.Canned) == 0 && len(who.URIs) == 1 && len(who.DisplayNames) == 0 {
				switch who.URIs[0] {
				case "http://cam.qcloud.com/groups/global/AllUsers", "http://cam.qcloud.com/groups/global/AuthenticatedUsers":
					return true, true
				}
			}
		case "CanonicalUser":
			return false, len(who.IDs) == 1 && strings.HasPrefix(who.IDs[0], "qcs::cam::uin/") &&
				!strings.Contains(who.IDs[0], "*") && len(who.URIs) == 0 && len(who.Canned) == 0 && len(who.DisplayNames) <= 1
		}
	case provider.HuaweiECS:
		if who.Type != "" || len(who.URIs) != 0 || len(who.DisplayNames) != 0 {
			return false, false
		}
		if len(who.Canned) == 1 && len(who.IDs) == 0 && who.Canned[0] == "Everyone" {
			return true, true
		}
		if len(who.Canned) == 0 && len(who.IDs) == 1 && strings.TrimSpace(who.IDs[0]) != "" {
			return strings.Contains(who.IDs[0], "*"), true
		}
	}
	return false, false
}

func bucketACLPermission(permission string) (provider.BucketACL, bool) {
	switch permission {
	case "READ", "READ_ACP":
		return provider.BucketACLRead, true
	case "WRITE":
		return provider.BucketACLWrite, true
	case "WRITE_ACP", "FULL_CONTROL":
		return provider.BucketACLAdmin, true
	}
	return "", false
}
