package publiccloud

import (
	"context"

	"with-cloud-manager/internal/provider"
)

func (c *Client) updateTencentDNSTXT(ctx context.Context, target tencentDNSRecordInput, change provider.DNSRecordUpdate) (string, error) {
	target.Status = "ENABLE"
	params := struct {
		tencentDNSRecordInput
		SubDomain, RecordLine, RecordLineId, Value string
		TTL                                        int
	}{
		tencentDNSRecordInput: target, SubDomain: dnsRelativeName(change.Zone.Name, change.Record.Name),
		RecordLine: "默认", RecordLineId: change.Record.Line, Value: change.Values[0], TTL: change.TTL,
	}
	var result struct {
		RecordId  uint64
		RequestId string
	}
	if err := c.tencentDNS(ctx, "ModifyTXTRecord", params, &result); err != nil {
		return "", err
	}
	if result.RequestId == "" || result.RecordId != target.RecordID {
		return "", &provider.Failure{Kind: provider.InvalidResponse}
	}
	return result.RequestId, nil
}
