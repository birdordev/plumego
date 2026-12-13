# 原始实例事件接入

部署 [inventory_event.js](inventory_event.js) 可将云服务产生的原始实例通知交给云管盘点。选择厂商当前地域支持的 Node.js 18 或更新运行时，函数仅使用 Node.js 内置模块。三家云的函数入口均设为 `inventory_event.handler`。函数返回前等待云管持久受理，重复投递使用相同回执。云管控制器按已登记的账号与地域发起实例盘点。

## 云端触发器

为每个云账号及地域配置独立的私有事件函数，只让对应的云服务触发器调用。云服务触发器提供来源身份，函数使用云管服务凭据提交。部分原始格式缺少账号或项目字段时，云管根据已授权的函数部署范围定位资源。函数的目标 URL、远端身份和地域来自部署配置。

| 厂商 | 产品与接入设置 | 云管处理的通知 |
| --- | --- | --- |
| 腾讯云 | 在当前账号的云服务默认事件集中设置 CVM 告警规则，过滤目标地域，使用 SCF 事件函数作为目标。传递单条完整事件。 | `cvm.cloud.tencent` 的 CVM 告警，接受实例 ID 或带匹配 UIN 和地域的 CVM QCS 主题。部署地域应与事件的规范地域一致。 |
| 阿里云 | EventBridge 选官方来源 `acs.ecs` 和实例生命周期状态变化，函数计算接收完整的单条 CloudEvents 事件。 | `ecs:Instance:StateChange`。检查账号和事件主题中的资源地域，接收事件的地域字段可以不同。 |
| 华为云 | 在目标 IAM 项目的云审计服务创建关键操作通知，以 FunctionGraph 为目标，筛选 ECS 创建、删除、开机、关机和重启。 | `cts` 内的成功 ECS 操作。核对账号以及通知中出现的 IAM 项目和地域，支持以 `user.domain.id` 提供账号的兼容格式。 |

厂商设置参考 [腾讯云 EventBridge 与 SCF](https://cloud.tencent.com/document/product/248/87568)、[腾讯云 Node.js 函数入口](https://intl.cloud.tencent.com/ind/document/product/583/46770)、[阿里云 ECS 事件订阅](https://www.alibabacloud.com/help/zh/ecs/user-guide/use-eventbridge-to-quickly-subscribe-to-ecs-events)、[阿里云 Node.js 函数入口](https://www.alibabacloud.com/help/en/functioncompute/request-handlers)、[华为云 CTS 通知目标](https://support.huaweicloud.com/api-cts/cts_api_0312.html)、[华为云 FunctionGraph 触发事件](https://support.huaweicloud.com/intl/en-us/devg-functiongraph/functiongraph_02_0410.html)和[华为云 ECS 审计操作](https://support.huaweicloud.com/usermanual-ecs/ecs_03_1101.html)。

## 云管和函数配置

先按[事件触发盘点](../../README.md#事件触发盘点)升级云管。在目标租户、项目和账号下启用所需地域的 `instance` 盘点计划。为函数登记具有有效项目成员资格的专用服务身份，在账号的「盘点事件来源」中授予权限，并按云平台的秘密管理方式注入服务令牌。

| 环境变量 | 值 |
| --- | --- |
| `CLOUD_MANAGER_INVENTORY_EVENT_URL` | 云管 HTTPS 的完整地址，路径为 `/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/native`。 |
| `CLOUD_MANAGER_API_TOKEN` | 该函数的云管服务凭据。 |
| `CLOUD_MANAGER_INVENTORY_EVENT_REMOTE_IDENTITY` | 云管已核验的远端身份。腾讯云和阿里云使用账号 ID，华为云使用 `账号ID:项目ID`。 |
| `CLOUD_MANAGER_INVENTORY_EVENT_REGION` | 云资源所在的规范地域，和盘点计划一致。 |

将 `inventory_event.js` 放在函数代码包根目录。运行超时需覆盖发送和接收响应的时间，函数单次 HTTP 超时为六秒。函数接受一条事件对象，经 HTTPS 发送到配置的固定地址并等待 HTTP 202。连接异常和其他响应会以失败上报给函数平台，由该平台执行重试和失败投递策略。错误日志保留错误类别和 HTTP 状态。

## 本地验证与现场验收

运行 `node --test deploy/inventory-event-function/inventory_event.test.js` 验证函数转发。也可用 `cloud-manager cloud-accounts inventory-event-submit-native TENANT PROJECT ACCOUNT < notice.json` 绕过云函数测试同一服务端合同。请求体包含 `remote_identity`、`region` 和单个原始 `event` 对象，上限 128 KiB。

每家云分别从真实触发器交付一条受支持通知，确认云管返回对应计划回执，再投递同一通知验证同一回执。核对错地域、错账号或撤销来源的请求被拒绝，并在控制器看到匹配范围的盘点接续。如需验证错误重试，使用隔离测试部署暂时断开函数到云管的连接并恢复，确认平台的重试记录和云管回执一致。
