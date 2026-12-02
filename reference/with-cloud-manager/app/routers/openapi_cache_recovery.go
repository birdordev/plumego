package routers

import (
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

func cacheRecoveryRequestBody() *openapi.RequestBody {
	body := transport.ServiceCatalogBody([]string{
		"account", "region", "source_id", "backup_id", "backup_operation_id", "name", "vpc_id", "subnet_id", "security_group_id", "zone", "destination_id", "destination_mode",
	}, false)
	properties := body.Content["application/json"].Schema.Properties
	properties["destination_revision"] = openapi.Integer
	properties["proxy_multi_db"] = openapi.Boolean
	body.Description = "If-Match uses the source ownership revision. Tencent requires a security group. Alibaba uses a numeric full backup ID, a cloud-native cluster backup set ID, or backup_operation_id for a completed classic cluster backup. With backup_operation_id omit backup_id. Huawei requires destination_id and destination_revision for a prepared isolated DCS instance. Omit destination_mode for master/standby, or specify cluster or proxy for the same source and target topology. Set proxy_multi_db only for a source and target Proxy Cluster with multi-DB enabled."
	return body
}
