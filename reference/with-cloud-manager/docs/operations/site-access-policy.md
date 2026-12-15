# 网站访问策略

在网关配置或 `sites` 的单个站点配置中添加可选的 `access_policy`。网关策略作用于同一网关版本管理的站点，站点策略只作用于该域名。请求必须同时满足两层策略。未配置策略的站点沿用原有路由。

```json
{
  "allow_cidrs": ["127.0.0.1/32", "192.0.2.0/24"],
  "deny_cidrs": ["192.0.2.128/25"],
  "deny_path_prefixes": ["/private", "/maintenance"],
  "log_blocks": true
}
```

- `allow_cidrs` 非空时，只接受列出的网段。地址须写为规范的 IPv4 或 IPv6 CIDR。配置来源网段时保留 `127.0.0.1` 对站点健康探针的访问。
- `deny_cidrs` 命中的请求返回 `403`，即使同时命中允许网段。网段规则按 Caddy 看见的直接连接地址生效，适用于客户端直接连接 Caddy 的部署。策略不会把客户端提供的转发头当成来源地址。独立 TLS 入口可使用路径策略，此模式下配置 CIDR 会被拒绝。 [Caddy 请求来源匹配](https://caddyserver.com/docs/caddyfile/matchers#remote_ip)
- `deny_path_prefixes` 匹配对应路径及其子路径。例如 `/private` 匹配 `/private/report`，相邻的 `/private-other` 仍可访问。路径匹配遵循 Caddy 的路径语义。禁止覆盖网关配置的健康路径。 [Caddy 路径匹配](https://caddyserver.com/docs/caddyfile/matchers#path)

三个列表各最多 16 项。命中的拒绝规则会在转发到源站之前返回 `403`。

## 命名请求规则

在任一层的 `access_policy` 中可增加 `deny_requests`。以下示例只拦截 `/forms` 及子路径下同时符合指定方法、请求头和查询参数的请求。

```json
{
  "log_blocks": true,
  "deny_requests": [
    {
      "id": "close-preview",
      "path_prefix": "/forms",
      "methods": ["POST"],
      "headers": {"X-Release-Mode": "preview"},
      "query": {"channel": "beta"}
    }
  ]
}
```

每层最多 8 条规则，标识须在该层唯一。路径范围必填。配置的请求维度必须同时匹配，方法列表中任一方法命中即可。查询参数和请求头按 Caddy 的值匹配语义处理。采用精确值，拒绝通配符、占位符及常见凭据字段。会覆盖 GET 健康探针的规则在加载时被拒绝。 [Caddy 请求匹配](https://caddyserver.com/docs/caddyfile/matchers)

网关层先于站点层。在同一层，原有网段和路径规则先执行，再按配置顺序运行命名规则。首条拒绝规则负责返回响应。启用日志时，命名规则还会将 `gateway/<id>` 或 `site/<id>` 写入 `plumego_access_rule` 字段。该字段仅记录规则标识。

### 请求体字面量匹配

在命名规则中添加可选的 `body_contains`，并显式选择 POST、PUT、PATCH 或 DELETE 中的一个或多个方法。控制台「网站访问策略」使用同一字段。示例规则可用 `"body_contains": "release_mode=preview"` 检查表单中的公开标记。

路径、方法和已填写的请求头及查询条件全部命中后，网关才检查请求体。正文规则匹配 1–128 个可打印 ASCII 字符组成的大小写敏感字面量。匹配发生在原始字节上，包括原始表单、JSON 或文本。应用所需的 JSON 解码、表单解码和语义校验仍由源站完成。避免将凭据作为规则值。

检查范围内的请求体最多 16 KiB，超限返回 `413`，包含 `Content-Encoding` 的请求返回 `415`。正文命中返回 `403`，符合限额且未命中的正文按原字节转发。只有正文命中的 `403` 计入对应的命名规则拦截。访问策略日志不采集正文。部署时使用已验收的 Caddy 2.11.9 或更新的受支持版本，并在现场验证超限请求的状态。 [Caddy 请求体大小限制](https://caddyserver.com/docs/caddyfile/directives/request_body)

启用、修改和解除策略均提交新网关版本，通过控制台预检或 `site-delivery gateway-plan` 生成审批请求。连接器核对候选规则生成的路由摘要以及当前网关版本，写入后读回并验证 HTTPS 健康。回退时用上一版本的完整站点配置生成基于当前网关状态的新计划，再走正常审批。已有站点退役流程可识别平台生成的规则，同时核对批准的源站。 [网关审批与退役](application-delivery.md)

## 在控制台编辑

项目管理员可在站点连接器的「应用交付 → 网站访问策略」导入当前使用的普通网关配置，文件上限为 64 KiB。选择「网关下所有站点」或具体域名编辑策略。同一草稿可以修改多个范围。命名规则支持新增、删除和调整顺序。当前范围可以恢复到导入时的策略。

查看变更前后的策略，填入新的网关版本并下载候选文件。其余站点和源站引用随候选文件保留。原配置和候选配置只在浏览器内处理。切换交付工具或刷新页面前，需要先下载尚待使用的候选配置。

### 从控制台预检并提交审批

应用迁移 `0451_local_gateway_release_preflight`，升级 API、连接器、告警控制器和控制台。由站点管理员把候选文件放入仅执行账户可读写的位置，并在连接器配置中登记：

```json
{
  "gateway_release_profiles": ["/srv/site-delivery/managed-v2.json"],
  "operation_workers": 1,
  "operation_journal": "/srv/site-delivery/journal"
}
```

在「应用交付 → 网关发布与接管」选择候选版本并核对当前路由。连接器读取受保护的 Caddy 管理套接字，为新增、变更或接管的域名生成预检计划。发布预览显示源站配置、路由结构及访问规则的变更。规则计数基于实际生成的 Caddy 路由，一条修改按移除旧规则和新增新规则统计，仍保留的规则顺序变化另行标记。遇到自定义处理器时，预览标记路由结构变更。源站地址、完整规则和匹配值保存在站点。

手工管理的现有路由可设置 `"lifecycle": "adopt"`，并将配置加入 `gateway_release_profiles`。接管预检逐个核对完整路由，预览只列出归属将改变的域名。需要同时调整上游或访问规则时，先以当前配置完成接管，再提交单独的发布计划。批准后按预检时的路由修订写入，执行遵守目标租约。回执丢失时，连接器按实际路由和 HTTPS 探针只读确认。

提交后需要独立审批。预检差异随计划摘要提交，站点连接器重新计算差异并核对当前配置基线，写入使用 Caddy 的 `If-Match`。升级前已有的审批按原计划核对，操作历史仍可查看。应先升级中央服务和控制台，再升级连接器，以便接受新版预检差异。响应丢失后通过路由和 HTTPS 状态只读对账。 [Caddy 配置 API](https://caddyserver.com/docs/api#concurrent-config-changes)

此入口处理常规新增和修改。移除域名使用已有的站点退役流程。回退规则时，将上一版规则写入新的候选版本，并以当前路由为基线发起预检。站点撤回候选版本后，平台会拒绝新审批或写入授权，直至重新发布同一代次。

### 手工导入计划

现有 CLI 提交方式继续可用。下列命令会核对规范 CIDR、健康探针、站点制品、管理套接字及当前路由。

```sh
umask 077
chmod 600 /srv/site-delivery/managed-v2.json
site-delivery gateway-plan -gateway /srv/site-delivery/managed-v2.json -id access-v2 > /srv/site-delivery/access-v2.plan.json
```

在站点连接器的 `gateway_profiles` 中登记候选配置，再在应用交付页导入生成的操作计划，沿用独立审批和执行回执。保留上一版配置用于回退。

## 拦截统计

启用 `log_blocks` 后，该层策略命中的拒绝请求会在 Caddy JSON 访问日志追加固定标记。部署须启用 Caddy 访问日志，使用支持 `log_append` 的构建，并将对应站点日志加入连接器的 Caddy 网站流量源。该选项只在实际返回拒绝响应时记录，网关不会把标记写到 HTTP 响应头。源站返回的普通 403 继续计入客户端错误。 [Caddy 访问日志字段](https://caddyserver.com/docs/caddyfile/directives/log_append)

应用迁移 `0446_local_website_gateway_blocks` 并升级 API、连接器和控制台。站点流量页展示「网关拦截」汇总、趋势及路由计数，沿用现有分钟明细和 UTC 日汇总的保留周期。升级前没有标记的日志和历史计数保持原样。中心只接收聚合计数和既有路由别名。

应用迁移 `0447_local_website_gateway_rules` 并升级 API、告警控制器、连接器和控制台后，站点流量页可按命名规则展示所选时间窗内的前 20 项。每个站点每天最多纳入 64 个标识，已记录的规则优先保留。未展示的规则、未命名拦截及超出上限的计数并入「其他及未归属拦截」，拦截总量保留全部数据。规则统计与流量游标一并提交，重试不会重复累加。此前已消费的访问日志无需重传，其已有拦截数归入未归属。
