# Pod 监控验收

## 真实集群

从站点内运行连接器。先核对私网 API Server 地址、解析结果、TLS CA、身份命名空间 UID 和只读 ServiceAccount UID，再把对应项目、连接器、集群锚点和命名空间登记到工作台。凭据轮换、文件权限和配置字段见[私网连接器](../inventory/local-connectors.md#纳管私网-kubernetesk3s)。

| 环境 | 站点入口 |
| --- | --- |
| 机房 Kubernetes、开发 k3s | 在集群管理网络中运行连接器。配置集群地址、网段、CA 和身份 UID |
| 腾讯云 TKE | 从能访问该集群内网 API Server 的主机接入。 [TKE 内网访问](https://cloud.tencent.com/document/product/457/48164) |
| 阿里云 ACK | 使用已批准的私网端点及访问控制范围。 [ACK 集群连接](https://help.aliyun.com/zh/ack/ack-managed-and-ack-dedicated/user-guide/access-clusters/) |
| 华为云 CCE | 从可访问 CCE 管理地址的站点接入。 [CCE 集群访问配置](https://support.huaweicloud.com/usermanual-cce/cce_10_0783.html) |

每个集群记录版本、命名空间、Pod 数量、连接器及实际启用的数据源。先在隔离的验收命名空间验证以下行为。

1. 用查看者和管理者分别打开工作台。已授权查看者能读清单和指标，只有管理者能登记范围和申请日志诊断。外部项目读取、未绑定范围上报和撤销连接器后的上报被拒绝。
2. 创建并重建测试 Pod，确认新旧 UID 独立。模拟断连、令牌轮换或 Kubernetes 资源版本过期，确认待恢复时仍显示旧基线和新鲜度，恢复后展示完整清单。
3. 对比 Kubernetes `Metrics API` 和控制台的实际用量、覆盖率及采样时间。关掉可选来源后，确认缺失显示为缺测。配置 Prometheus 时逐项检查该集群的 UID 标签、网络收发、CPU 限流与 15 分钟曲线。
4. 保持一个测试 Pod 异常超过两分钟，验证告警、确认、源断连和恢复。对同一 Pod 验证事件时间线、上一容器实例的日志诊断及关联的发布或回滚回执。
5. 在简体中文、繁体中文和英文下核对首屏、筛选分享链接、空态和错误态。在手机和桌面验证表格滚动、图表操作及键盘焦点。

## 本地容量门槛

在专用 PostgreSQL 上运行以下命令。测试创建独立 schema 后自动删除，需要数据库用户具备创建 schema 的权限。

```sh
CLOUD_MANAGER_TEST_DATABASE_URL="$POD_TEST_DSN" CLOUD_MANAGER_POD_CAPACITY=1 \
  go -C reference/with-cloud-manager test -v -timeout=120s ./app/integration/api \
    -run '^TestAcceptancePodMonitorCapacity$' -count=3
```

夹具包含 5 个集群，每个集群 2,000 个 Pod，各有当前用量和七天分钟汇总。300 个客户端在 250 毫秒内开启浏览轮次，使用同一个应用实例和 32 个数据库连接，每个客户端请求列表、概览和 15 分钟时序。列表和概览各自的 P95 门槛为 300 毫秒，首次及并发 15 分钟查询的门槛为 2 秒。首次查询从应用实例启动后计时，PostgreSQL 已完成装数和分析。测试还检查游标跨集群、跨排序、基线轮换，以及返回条数和 CPU 总量。

真实部署使用相同的请求负载，再增加实际接入延迟、连接器上报和租户混合负载。记录 PostgreSQL 连接池、限流事件、存储增长，以及站点断连和恢复期间的响应分位数。
