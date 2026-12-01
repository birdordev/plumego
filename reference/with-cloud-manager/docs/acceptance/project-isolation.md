# 目标环境双租户隔离验收

[返回验收目录](../../acceptance.md)

在同一台候选 API 上准备两个不同租户的沙箱项目，每边登记一个可见实例、一条属于该实例的批次操作及其事件，以及一条对应的控制台授权记录。建议两边使用相同的本地项目名和云账号名，实例、操作、批次和授权标识分别独立。选取能在账号和地域筛选结果的首 200 条里出现的实例。

由独立审阅人固定 `isolation.json`。数据使用已有的受理与授权记录，验收器自身只发 GET，不创建操作、消费授权或连接厂商控制台。

```json
{
  "version": 1,
  "api_base": "https://cloud-sandbox.example.test",
  "api_revision": "0123456789abcdef0123456789abcdef01234567",
  "targets": [
    {
      "tenant": "lab-a", "project": "sandbox", "account": "primary", "region": "ap-guangzhou",
      "instance": "ins-sandbox-a", "operation": "operation-a", "batch": "batch-a",
      "console_grant": "00000000-0000-4000-8000-000000000001"
    },
    {
      "tenant": "lab-b", "project": "sandbox", "account": "primary", "region": "ap-guangzhou",
      "instance": "ins-sandbox-b", "operation": "operation-b", "batch": "batch-b",
      "console_grant": "00000000-0000-4000-8000-000000000002"
    }
  ]
}
```

通过环境配置 `CLOUD_MANAGER_API_URL`，并将两边相互独立、具有项目查看权限的服务凭据按清单顺序注入 `CLOUD_MANAGER_API_TOKEN` 和 `CLOUD_MANAGER_PEER_API_TOKEN`。不要将凭据写进清单或验收归档。

```sh
cloud-manager governance verify-project-isolation < isolation.json > isolation-report.json
```

每个项目先验证自己的资产列表、搜索、CSV 导出、实例详情、操作详情、事件历史、SSE 首帧、批次回执和控制台授权详情。正向结果须含有预先登记的样本。SSE 首帧须与同一操作的历史首条事件一致。随后用另一侧凭据访问同一资源，再在自己的项目路径中访问另一侧的资源标识。拒绝须返回标准的 403 响应，且响应只包含通用错误信息。跳转、缺失、请求失败、意外放行和拒绝响应夹带数据都会令命令返回非零。

独立诊断时可省略 `api_revision`。用于发布时填入候选构建的完整 Git 提交，并由代理原样转发 `X-Cloud-Manager-Build-Revision`。验收器逐条核对 200 和 403 响应的版本头。缺失、重复或值不一致时，该条结果记录 `api_revision_unverified`，命令返回非零。

归档清单原始字节与验收结果。结果记录清单的 SHA-256、采集起止时间，以及每条探测的租户、项目、探测项、方向、HTTP 状态、构建版本和验证结论。将两份文件接入[签名发布门禁](release.md#双租户隔离发布证据)。该命令验收指定样本的只读隔离。写入隔离、厂商控制台交互和容灾仍按各自的现场用例验证。

## 在途操作事件撤权

使用独立的 PostgreSQL 测试连接运行双 API 实例回归。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
  go -C reference/with-cloud-manager test -race ./app/integration/cloud \
  -run '^TestAcceptanceOperationEventPageExpiresUnderBackpressure$' -count=1
```

用例在第一个 API 读入多条事件后暂停发送，在第二个 API 撤销读取者的项目成员权限。发送恢复时，已过期的授权快照必须停止发送剩余事件，重连返回 403。恢复成员权限后，用客户端最后完整接收的游标续读，第一条事件必须是原快照中尚未送达的下一条。

## 原生控制台中转撤权

使用独立的 PostgreSQL 测试连接运行 OpenStack 和三家优先云的回归。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$TEST_DATABASE_URL" \
  go -C reference/with-cloud-manager test -race ./app/integration/console \
  -run '^TestAcceptance(OpenStack|PriorityCloud)NativeConsole$' -count=1
```

测试先建立真实的本地 TLS 和 WebSocket 中转，并在浏览器侧阻塞厂商数据的写入。第二个 API 实例提交撤权后，两端均须关闭，数据库须记录中转已结束。另一个场景在厂商返回 101 后、浏览器升级前提交撤权，浏览器须收到 412，未转发的厂商连接也须关闭。
