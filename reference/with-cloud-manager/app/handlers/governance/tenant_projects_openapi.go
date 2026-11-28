package governance

import (
	"maps"

	"github.com/birdordev/plumego/x/openapi"
)

func TenantProjectsOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	project := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "role": openapi.String, "organization": openapi.String, "organization_revision": openapi.String,
	}}
	receipt := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "initial_admin": openapi.String, "created": openapi.Boolean, "organization": openapi.String,
	}}
	event := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "action": openapi.String, "subject_id": openapi.String, "principal": openapi.String,
		"actor": openapi.String, "revision": openapi.String, "active": openapi.Boolean,
		"organization": openapi.String, "organization_parent": openapi.String, "organization_name": openapi.String,
		"occurred_at": {Type: "string", Format: "date-time"},
	}}
	common := tenantAdministrationResponses()
	list := maps.Clone(common)
	list["200"] = projectAccessResponse(projectAccessPageSchema(project), "租户项目目录。只有调用者同时属于该项目时才返回 role。")
	hints["GET "+TenantProjectsRoute] = openapi.Op{OperationID: "listTenantProjects", Security: readAuth,
		Params: projectAccessPaging(), Responses: list}
	create := maps.Clone(common)
	create["201"] = projectAccessResponse(receipt, "项目已创建，或相同请求的既有回执。")
	create["404"] = openapi.Response{Description: "初始管理员须为当前租户已启用的人员身份，且指定的组织必须存在"}
	create["409"] = openapi.Response{Description: "项目 ID 已存在且创建参数不同，或目标组织已归档"}
	create["413"] = openapi.Response{Description: "请求正文超过 1 KiB"}
	create["415"] = openapi.Response{Description: "不支持的媒体类型"}
	hints["POST "+TenantProjectsRoute] = openapi.Op{OperationID: "createTenantProject", Security: writeAuth, Responses: create,
		Body: projectServiceBody("id 和 initial_admin 均必填。organization 可指定同租户已启用的组织。", map[string]openapi.Schema{"id": openapi.String, "initial_admin": openapi.String, "organization": openapi.String})}
	audit := maps.Clone(common)
	audit["200"] = projectAccessResponse(openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &event}, "next_after": openapi.String,
	}}, "按事件序号读取租户管理审计。")
	params := projectAccessPaging()
	params[0].Description = "上一页的 next_after"
	hints["GET "+TenantAuditRoute] = openapi.Op{OperationID: "listTenantAdministrationEvents", Security: readAuth,
		Params: params, Responses: audit}
}

func tenantAdministrationResponses() map[string]openapi.Response {
	return map[string]openapi.Response{
		"400": {Description: "请求无效"}, "401": {Description: "凭据缺失或无效"},
		"403": {Description: "当前身份没有目标租户的管理授权"}, "503": {Description: "租户存储不可用"},
	}
}
