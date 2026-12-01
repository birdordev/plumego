# 目标环境双租户隔离验收

[返回验收目录](../../acceptance.md)

在同一台候选 API 上准备两个不同租户的沙箱项目，每边登记一个可见实例、一条属于该实例的批次操作及其事件，以及一条对应的控制台授权记录。建议两边使用相同的本地项目名和云账号名，实例、操作、批次和授权标识分别独立。选取能在账号和地域筛选结果的首 200 条里出现的实例。

由独立审阅人固定 `isolation.json`。数据使用已有的受理与授权记录，验收器自身只发 GET，不创建操作、消费授权或连接厂商控制台。

```json
{
  "version": 1,
  "api_base": "https://cloud-sandbox.example.test",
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

归档原始清单、带清单 SHA-256 的结果、候选部署版本及验收窗口。结果只记录租户、项目、探测项、方向、HTTP 状态及验证结论。该命令验收指定样本的只读隔离。写入隔离、厂商控制台交互和容灾仍按各自的现场用例验证。
