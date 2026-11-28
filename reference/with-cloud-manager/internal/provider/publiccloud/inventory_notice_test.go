package publiccloud

import (
	"errors"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestInventoryNoticeOwnerAndScope(t *testing.T) {
	const tcEvent = `{"id":"event-1","source":"cvm.cloud.tencent","type":"cvm:ErrorEvent:PingUnreachable",
		"region":"ap-guangzhou","subject":"ins-example"}`
	const aliEvent = `{"id":"event-1","source":"acs.ecs","specversion":"1.0","type":"ecs:Instance:StateChange",
		"subject":"acs.ecs:cn-hangzhou:1234:215672","aliyunaccountid":"1234","aliyunregionid":"cn-beijing"}`
	const hwEvent = `{"cts":{"trace_id":"event-1","trace_name":"startServer","service_type":"ecs","resource_type":"vm",
		"code":202,"user":{"domain":{"id":"domain-id"}}}}`
	for _, test := range []struct {
		name, cloud, region, identity, event string
		want                                 error
	}{
		{"tencent plain", provider.TencentCVM, "ap-guangzhou", "1234", tcEvent, nil},
		{"tencent qcs", provider.TencentCVM, "ap-guangzhou", "1234", strings.Replace(tcEvent, "ins-example",
			"qcs::cvm:ap-guangzhou:uin/1234:instance/ins-example", 1), nil},
		{"tencent other owner", provider.TencentCVM, "ap-guangzhou", "1234", strings.Replace(tcEvent, "ins-example",
			"qcs::cvm:ap-guangzhou:uin/4321:instance/ins-example", 1), ErrForeignInventoryNotice},
		{"tencent other region", provider.TencentCVM, "ap-shanghai", "1234", tcEvent, ErrForeignInventoryNotice},
		{"alibaba resource region", provider.AlibabaECS, "cn-hangzhou", "1234", aliEvent, nil},
		{"alibaba delivery region is not resource region", provider.AlibabaECS, "cn-beijing", "1234", aliEvent, ErrForeignInventoryNotice},
		{"alibaba different original owner", provider.AlibabaECS, "cn-hangzhou", "1234",
			strings.Replace(aliEvent, `"aliyunaccountid"`, `"aliyunoriginalaccountid":"9999","aliyunaccountid"`, 1), ErrForeignInventoryNotice},
		{"huawei legacy context", provider.HuaweiECS, "cn-north-4", "domain-id:project-id", hwEvent, nil},
		{"huawei project", provider.HuaweiECS, "cn-north-4", "domain-id:project-id",
			strings.Replace(hwEvent, `"code"`, `"domain_id":"domain-id","project_id":"project-id","code"`, 1), nil},
		{"huawei other project", provider.HuaweiECS, "cn-north-4", "domain-id:project-id",
			strings.Replace(hwEvent, `"code"`, `"project_id":"other-project","code"`, 1), ErrForeignInventoryNotice},
		{"huawei ignored failed mutation", provider.HuaweiECS, "cn-north-4", "domain-id:project-id",
			strings.Replace(hwEvent, "202", "403", 1), ErrInvalidInventoryNotice},
		{"other platform", provider.TencentCVM, "ap-guangzhou", "1234", aliEvent, ErrInvalidInventoryNotice},
		{"native event is not a batch", provider.TencentCVM, "ap-guangzhou", "1234", "[" + tcEvent + "]", ErrInvalidInventoryNotice},
		{"missing vendor ID", provider.AlibabaECS, "cn-hangzhou", "1234", strings.Replace(aliEvent, "event-1", "", 1), ErrInvalidInventoryNotice},
	} {
		t.Run(test.name, func(t *testing.T) {
			scope := InventoryNoticeScope{Provider: test.cloud, RemoteIdentity: test.identity}
			notice := InventoryNotice{RemoteIdentity: test.identity, Region: test.region, Event: []byte(test.event)}
			key, err := notice.EventID(scope)
			if !errors.Is(err, test.want) {
				t.Fatalf("EventID: %q, %v, want %v", key, err, test.want)
			}
			if err != nil {
				return
			}
			const digest = "ce36863f51b6baf9d16397ffb3e9af506b284a816f72d487e55943c1fd974d6d"
			if key != "native:"+test.cloud+":"+digest {
				t.Fatalf("unexpected stable delivery key: %q", key)
			}
			notice.RemoteIdentity += "-other"
			if _, err := notice.EventID(scope); !errors.Is(err, ErrForeignInventoryNotice) {
				t.Fatalf("unbound relay received access: %v", err)
			}
		})
	}
}
