# 浏览器和云厂商控制台

[返回云管文档目录](../../README.md)

## 浏览器控制台

控制台位于 `/console`。可切换项目、筛选资源、查看操作与事件、预览和提交批次。独立审批人可在操作详情批准、拒绝或处置待复核项。项目角色由本地成员表决定。

资源变更表单与服务目录实例申请在提交断连或结果不明时，使用原幂等键向 PostgreSQL 主库查询操作。查到记录后直接打开原操作详情。暂时查不到时，可在当前控制台保留原表单内容并再次提交，服务目录也提供原申请重试入口。控制台再次写入前会先查询原操作，只在主库返回查无记录后用原请求重新提交。查询不可用时等待恢复。回查反映主库当前可见的记录，备库持久化保障以原提交的回执为准。 [操作回执回查](../acceptance/release.md#查询下一项批准操作)

批量操作沿用同一恢复流程，查到原批次后按提交顺序展示每项当前状态。批量页面也可选择「提交幂等键」直接查询自己提交的批次。已知批次 ID 的项目成员仍可按 ID 查询。 [批量实例操作](project-operations.md#批量实例操作)

### 前端开发

控制台使用 React、Vite、严格模式 TypeScript 和 Zod，源码位于 `app/handlers/console/web/src`。

控制台支持简体中文、繁体中文和英文。登录页及工作区可切换语言。首次访问按浏览器语言匹配，无法匹配时使用默认语言。选择会记录到当前浏览器，切换时保留当前项目和页面链接。

语言配置集中在 [src/shared/i18n](../../app/handlers/console/web/src/shared/i18n)。`locales.json` 指定默认语言，`messages/` 下的目录名决定支持哪些语言。每种语言的 `messages/<locale>/startup.json` 管理站点标题、语言名称和启动反馈。`messages/<locale>/console/` 按业务管理页面、表单和操作反馈。共用文案放在 `common.json`，云厂商显示名放在 `providers.json`，数据库引擎显示名放在 `assets-databases.json`。

组件通过 `translate(key, value)` 读取文本。`translateRich(key, element, value)` 用于带有命令、时间、强调等 React 元素的完整句子。词库中的 `{{0}}` 对应首个插值参数，译者可以按语言调整位置。两种调用共用消息键和占位符校验。源码检查覆盖正文、标题和无障碍文案中的译文拼接。日期、数字、百分比、秒数和界面列表通过 [src/shared/display](../../app/handlers/console/web/src/shared/display) 使用当前语言的 `Intl` 格式。

在前端目录运行 `npm run locale:init -- fr`，可按默认语言的目录结构在 `src/shared/i18n/drafts/fr/` 生成待翻译的 JSON。草稿可随翻译进度提交，正式构建只加载 `messages/` 下的已发布语言。目录名使用规范的 BCP 47 语言标签，`startup.json` 中的 `console.languageName` 使用该语言自己的名称。

语言默认从左到右书写。添加阿拉伯语等从右到左书写的语言时，在对应草稿目录创建 `locale.json`，内容为 `{"direction":"rtl"}`。发布时会一同校验并转移此文件。页面、语言选项和无脚本提示都使用词库声明的方向。变更已发布语言的 `locale.json` 后，请重启正在运行的 Vite 开发服务器。

默认词库新增文案后，运行 `npm run locale:sync -- fr` 可补齐草稿缺少的文件和消息键。新增键的值留空，已有译文保留。发布前根据校验提示清理过期键并调整占位符。

填完译文后运行 `npm run locale:publish -- fr`。发布与构建共用词库和源码检查，核对已发布词库与草稿的文件结构、源码使用的翻译键和插值。全部通过后才将草稿移动到 `messages/fr/`，校验失败时可在原目录继续修改。Vite 会自动登记该语言，并生成语言选项和按需加载的词库。新增语言只需提交对应语言目录的 JSON。带动态值的句子、提示和无障碍标签统一在词库里声明，通过插值传入名称、状态、数量等值。操作或状态使用业务字段决定，并选择对应的消息键。显示数量先经过 `formatNumber`，标识和版本值保留原样。

在前端目录运行 `npm run check:locales` 校验已发布词库，并核对源码中的翻译键、插值及 JSX 文案。`npm run build` 也会执行该检查。空译文、缺失的业务文件、重复键或插值不一致会报错。翻译可调整 `{{0}}`、`{{1}}` 等插值的顺序或重复引用，须保留每个参数的编号。运行 `npm run check:locales -- --list` 可查看业务消息键及插值参数数量。默认语言排在首位，其余按语言标签排序。控制台依次尝试 URL 的 `lang` 参数、已保存的选择和浏览器语言，最后使用默认语言。匹配尊重显式声明的文字系统，例如 `zh-Hant` 匹配繁体中文。工作区跳转和退出登录会保留 URL 指定的语言。修改现有 JSON 后，刷新页面会重新校验。发布语言或变更已发布的语言目录及词库文件名后，重启正在运行的 Vite 开发服务器。

| 目录 | 职责 |
| --- | --- |
| `main.tsx` | 挂载 React 应用和载入基础样式 |
| `app/routes/` | `resources.ts`、`operations.ts`、`governance.ts` 和 `billing.ts` 分别声明业务页面、导航权限及列表加载器。`registry.ts` 登记页面标识，`project-page.tsx` 封装按需渲染 |
| `app/workspace/` | `AuthenticatedWorkspace.tsx` 装配工作区。`navigation.ts` 声明菜单分组和页面说明。会话与项目切换、列表导航及批次草稿分别由各自的模块管理 |
| `features/overview/` | 总览页面、盘点指标和活动列表。通过已登记的读取器使用资产盘点、操作和告警接口 |
| `features/<业务>/` | 页面、表格、筛选、`api.ts`、`schema.ts` 和该业务的 `collection.ts`。复杂详情和表单按工作流分目录，业务专用样式随模块维护 |
| `features/session/` | 会话接口、当前项目和请求客户端。`login/` 管理登录页和专用样式。客户端向共用传输层提供 CSRF 信息 |
| `features/assets/` | 共用资产契约与资源专用操作。`inventory/` 管理清单页面、筛选和表格，`instances/` 管理实例选择、核对及实例行操作 |
| `features/catalog/` | 服务目录列表。`templates/` 管理模板发布、停用和历史版本，`launch/` 管理实例申请、收据及幂等重试 |
| `features/native-console/` | `grants/` 管理授权列表，`request/` 管理访问申请，`access/` 管理授权详情、审批、撤销及串口公钥发放 |
| `features/operations/` | `history/` 管理操作列表和筛选，`forms/` 管理变更请求与幂等键。`detail/review/` 管理审批、工单和人工复核，`detail/events/` 管理状态事件与分页，`detail/intents/` 按资源领域存放变更意图契约 |
| `features/batches/` | 页面和编辑流程装配。 `request/` 管理草稿表单、实例选择转换和输入契约，`preview/` 管理预览请求、结果契约和视图，`receipt/` 管理幂等提交、收据查询和结果视图 |
| `features/billing/reports/` | 账期与版本筛选、原币种费用、对账差额和归档摘要。账单、预算与分摊共用的查询字段在 `billing/schema.ts` |
| `features/billing/budgets/` | 月度预算查询、配置、版本校验和费用口径状态 |
| `features/billing/allocation/` | 规则预览与发布、历史分摊查询、按币种核对成本中心及版本追溯 |
| `shared/` | 同源传输、通用 Zod 契约、`collection/` 分页与筛选组件、`feedback/` 状态提示，以及 `detail/` 弹窗和表单生命周期。`display/` 提供日期格式和跨业务状态文案 |

新增列表时，在业务目录用 `schema.ts` 定义响应结构，由 `api.ts` 负责请求和校验，再在 `collection.ts` 用读取器创建类型化列表。页面通过 `useCollection` 订阅。页面、导航权限和列表加载器在 `app/routes/` 对应的业务模块声明，菜单位置在 `app/workspace/navigation.ts` 登记。路由只向页面传递实际所需的属性。会话、批次和详情也在请求边界通过 Zod 校验，组件从对应契约推导类型。

应用层负责装配业务与共用层。页面、交互 Hook、请求和 Zod 契约放在对应工作流目录，页面组装视图，Hook 管理交互及请求生命周期，`api.ts` 调用共用客户端，`schema.ts` 定义运行时契约并推导类型。同一业务内多条工作流共用的契约放在业务根目录。负载均衡和快照摘要由资源目录定义契约并推导组件属性，清单组合这些契约。资源类型、操作名称、授权用途等文案由各自业务的 `labels.ts` 维护。

`@/` 指向控制台 `src/`，映射定义在 `tsconfig.json`，Vite 和导入检查共用该配置。跨应用层、业务模块和共用层的源码模块导入使用 `@/`。同一业务模块内相邻文件使用 `./` 或单层 `../`，跨两层及以上的引用使用 `@/`。模块路径需直接指向目标。导入检查会拒绝路径内部的 `.`、`..` 和空段，以及 `/src/...` 等从站点根目录起算的写法。资产导出通过 `@/shared/i18n/runtime` 使用翻译，通过 `@/features/session/client` 使用会话请求。直接由 Node 运行的工具脚本使用 Node 自身支持的模块路径。

跨业务复用时，从能力所属模块直接导入 `scripts/feature-entrypoints.mjs` 登记的入口。应用装配可额外使用同一文件列出的应用入口。项目路由用显式字符串路径按需导入 `*Page.tsx` 和 `collection.ts`，批次页面在工作区按需装配。使用 `import type` 和 `export type` 声明纯类型依赖。`npm run check` 扫描 `src/` 中的 TypeScript 和 JavaScript，检查静态导入、重新导出、动态加载和类型引用。运行时导入使用 Vite 解析，样式文件和带 `?raw`、`?url` 等后缀的导入也按实际文件检查模块边界。读取资源内容、生成资源 URL 或启动独立 Worker 的引用不计入静态运行时循环。

工作区侧栏按资源、运维、治理、费用组织项目入口。页头集中显示项目切换、租户身份和角色。桌面可折叠侧栏，小屏用顶部按钮展开导航。浏览器保存浅色、深色或跟随系统的主题偏好及桌面侧栏状态。`app/styles/` 按基础样式、布局、导航、列表、报表、详情与响应式规则组织。

侧栏提供可分享的项目页面链接，例如 `/console?project=production&view=inventory-freshness&filter.dispatch_state=ready`。打开、刷新或前进后退时，控制台根据已登录身份恢复项目和页面。链接指向不可访问的项目时进入首个可查看项目的资源清单，页面不可访问时进入该项目的资源清单。从页头切换项目时，保留仍有权限访问的页面并重置列表筛选，其余情况打开目标项目总览。

资源清单、操作记录、项目告警、项目审计、KVM 运维、实例闲置分析和盘点新鲜度会把已提交的筛选写入链接。打开链接时回填表单并从第一页加载。「清除筛选」恢复默认条件，KVM 保留当前资源类型。分页游标、弹窗、未提交输入和批次草稿由当前页面管理。审计导出使用已提交的条件。

新增资产行操作时，在资源目录定义 `row-actions.ts`，通过资产清单的 `inventory/asset-actions.ts` 按资源类型接入。业务组件负责字段和校验，通过 `OperationForm` 提交带资源版本和幂等键的变更。共用弹窗通过 React 渲染内容，通过浏览器原生对话框管理焦点。

页面和列表读取器按访问加载，操作、负载均衡、DNS 和 Kubernetes 详情按打开加载。离开列表时会取消进行中的列表请求，迟到的分包也不会为旧页面发起请求。批量操作在同一项目内保留草稿。项目切换和会话退出会清空当前选择和草稿，关闭旧详情并取消旧项目的列表、批次、详情和审计导出读请求。已经发出的写请求仍可能在服务端完成，结果仅在发起请求的弹窗仍打开时展示。留在同一项目重试结果不明确的批次时，控制台对同一表单内容复用幂等键。分页和审计导出按已提交的筛选条件请求。Kubernetes 分页中途发现快照更新时要求重新加载。

在 `app/handlers/console/web` 目录使用 Node.js 22.12 或更新版本运行配置命令。

```bash
npm ci
npm run check
npm run build
```

`npm run build` 会生成供 Go 嵌入的 `_embedded` 产物及第三方许可证。Git 跟踪前端源码、构建配置和锁文件，`_embedded` 由本地或 CI 构建生成。生产访问 `/console`，使用同源会话和现有 CSP。入口脚本和样式禁用缓存。React 运行时、Zod 和业务代码按分包输出，带内容散列的分包使用不可变缓存。

使用 `npm run dev` 启动本地开发服务，访问 Vite 的 `/console/` 路径。可用 `CLOUD_MANAGER_DEV_API` 指向受控测试后端，代理仅转发项目 API 和会话接口。真实登录仍由受信 OIDC 网关完成，后端按配置验证请求源和 CSRF。

运行 `migrate` 后为 API 进程设置以下配置以启用控制台。

| 环境变量 | 用途 |
| --- | --- |
| `CLOUD_MANAGER_CONSOLE_ORIGIN` | 浏览器访问的完整 HTTPS 源，例如 `https://cloud.example.com` |
| `CLOUD_MANAGER_CONSOLE_ISSUER` | 网关使用的 OIDC 发行者，与本地人类主体的 `issuer` 完全相同 |
| `CLOUD_MANAGER_CONSOLE_PROXY_DNS` | 网关客户端证书中允许的确切 DNS SAN |
| `CLOUD_MANAGER_CONSOLE_PROXY_CA` | 用于验证网关客户端证书的 PEM CA 文件 |
| `CLOUD_MANAGER_CONSOLE_CERT` 和 `CLOUD_MANAGER_CONSOLE_KEY` | API 服务端 TLS 证书和私钥文件 |
| `CLOUD_MANAGER_CONSOLE_SESSION_BINDING` | 设为 `proxy-subject` 时，使用 Cookie 的会话读取、业务请求和退出都要通过同一发行者及主体校验。要求受信代理逐请求转发经验证的 `X-CMP-Subject` |

由 OIDC 网关执行登录流程，保护 `GET /console` 和 `POST /console/login`。网关验证用户身份后，从已验证的身份取得稳定 `sub`，覆盖上游登录请求的 `X-CMP-Subject`。网关须移除来自客户端的同名头，并使用配置的客户端证书通过 HTTPS 连接 API，同时验证 API 服务端证书。使用 Nginx 与 OAuth2 Proxy 时，可通过 `auth_request` 取得经过验证的用户标识。部署时需确认代理发出的标识确实对应 `sub`。浏览器访问路径保留原始 `Origin`。[OAuth2 Proxy 网关集成](https://oauth2-proxy.github.io/oauth2-proxy/7.11.x/configuration/integration/) · [Nginx 上游双向 TLS](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_ssl_certificate)

## Compose 多副本浏览器入口

向基础和 API 入口清单追加浏览器覆盖清单。OIDC 网关连接主机回环入口，验证入口服务端证书，并使用自己的客户端证书。入口向 API 副本出示另一张客户端证书，并核验 API 服务端证书中的服务名。API 副本共享 PostgreSQL 中的浏览器会话和控制台授权。

```sh
console_ingress=reference/with-cloud-manager/deploy/container/compose.console-ingress.yaml
docker compose -f "$compose" -f "$ingress" -f "$console_ingress" up -d --wait --scale api=2
```

在 `CLOUD_MANAGER_ENV_DIR/ingress-console.env` 设置入口配置，证书挂载到 `CLOUD_MANAGER_RUNTIME_DIR/ingress-console` 对应的容器路径 `/run/cloud-manager`。入口和 API 各有自己的证书目录，私钥仅授予对应运行身份读取权限。

| 入口变量 | 用途 |
| --- | --- |
| `CLOUD_MANAGER_CONSOLE_CERT` 和 `CLOUD_MANAGER_CONSOLE_KEY` | 入口服务端证书和私钥，OIDC 网关需信任证书并匹配名称 |
| `CLOUD_MANAGER_CONSOLE_PROXY_CA` 和 `CLOUD_MANAGER_CONSOLE_PROXY_DNS` | 入口验证 OIDC 网关客户端证书的 CA 和确切 DNS SAN |
| `CLOUD_MANAGER_INGRESS_UPSTREAM` | HTTPS 上游，默认 `https://api:8096`。API 服务端证书须覆盖该名称 |
| `CLOUD_MANAGER_INGRESS_UPSTREAM_CA` | API 服务端证书使用私有 CA 时设置 |
| `CLOUD_MANAGER_INGRESS_UPSTREAM_CERT` 和 `CLOUD_MANAGER_INGRESS_UPSTREAM_KEY` | 入口连接 API 所用的客户端证书和私钥。API 的 `CLOUD_MANAGER_CONSOLE_PROXY_CA` 和 `CLOUD_MANAGER_CONSOLE_PROXY_DNS` 对应这张证书 |

业务路径要求 OIDC 网关通过证书授权。入口将已验证主体转发给登录、读取会话、退出和基于 Cookie 的项目 API，并保留 Cookie、Origin、CSRF 和 WebSocket 升级。使用原生控制台时，OIDC 网关到入口这一段也须以 HTTP/1.1 转发升级。回环探针使用 HTTPS，`/readyz` 通过入口的上游证书访问 API。一个浏览器会话可在不同副本完成登录、读写和退出，原生控制台的已升级连接持续使用建立该连接的副本。

主机上的 [Nginx 与 OAuth2 Proxy 配置](../../deploy/oidc-gateway/README.md)提供 OIDC 登录、主体转发、上游双向 TLS 和验收步骤。

启用主体绑定时，先更新 OIDC 网关配置和入口镜像，再在所有 API 副本的 `api.env` 里设置 `CLOUD_MANAGER_CONSOLE_SESSION_BINDING=proxy-subject` 并重建 API 容器。浏览器更换 OIDC 身份后，旧 Cookie 的请求返回 401，重新登录会轮换云管会话。已建立的原生控制台连接由云管会话撤销、授权撤销和会话期限控制。

登录使用租户、发行者与主体标识匹配已经登记的 `human` 主体。浏览器得到有效期一小时的 Secure、HttpOnly、SameSite=Strict Cookie，共用 PostgreSQL 的 API 副本可以读取或撤销该会话。写请求须同时提供同源 `Origin` 和会话 CSRF 头。项目权限随请求重新校验。退出撤销本地会话，网关和身份提供方的退出由各自管理。CLI 继续支持 Bearer 调用。可定期运行 `go run ./cmd/cloud-manager sessions-purge` 清理过期会话，每次最多清理 1000 条。

## OpenStack 原生控制台访问

项目操作者从控制台资源清单选择本项目拥有的 OpenStack 实例，填写故障排查、维护或应急处置用途，由独立 `approver` 角色审批。账号须启用写权限。待审批申请有效期为 15 分钟，批准后有 5 分钟开始连接。仅原申请人的同源浏览器会话可使用授权，连接建立最多一次，转发生命周期最长 5 分钟。

申请、审批、连接占用、失败、断开和撤销记录在 `console_access` 类审计。拨号前以及厂商握手完成、浏览器升级前，服务会复查实例归属、请求人与审批人的成员代次、账号凭据代次和写权限。转发期间每 2 秒重新检查浏览器会话与授权。申请人或项目管理员可以撤销授权。服务检测到撤权时关闭浏览器与厂商两端，浏览器停止读取时也会完成中转关闭记录。连接失败后可以重新申请，原授权保持已使用状态。待审批或批准后超时的记录显示 `expired`。

| 端点 | 契约 |
| --- | --- |
| `GET /console-grants` 和 `GET /console-grants/{id}` | 项目成员查询，列表用 `limit` 和 `after` 续读，详情返回 `ETag` |
| `GET /console-grants/availability` | VNC 申请预检。浏览器会话携带 `account`、`region` 和 `asset_id`，通过时返回当前 `ownership_revision`。资格或配置不符返回 403 |
| `POST /console-grants` | 浏览器会话和 CSRF，`If-Match` 取实例当前归属版本，`Idempotency-Key` 标识申请。正文含 `account`、`region`、`asset_id`、`purpose`，返回 `201` 与 `Location` |
| `POST /console-grants/{id}/approval` | 独立审批人携带授权的 `If-Match`，正文提供 `decision` 为 `approve` 或 `reject` |
| `POST /console-grants/{id}/revoke` | 申请人或管理员携带授权的 `If-Match`，空正文 |
| `GET /console-grants/{id}/stream` | 使用申请人 Cookie 和准确的 `Origin` 发起 HTTP/1.1 WebSocket 升级 |

端点均位于 `/v1/tenants/{tenant}/projects/{project}` 下。CLI 使用已授权的服务凭据查询、审批或撤销。提交的人类身份和交互式连接使用浏览器会话。

```sh
go run ./cmd/cloud-manager console-grants list tenant-id project-id
go run ./cmd/cloud-manager console-grants get tenant-id project-id GRANT_ID
go run ./cmd/cloud-manager console-grants approve tenant-id project-id GRANT_ID --if-match 1
go run ./cmd/cloud-manager console-grants revoke tenant-id project-id GRANT_ID --if-match 3
```

启用步骤依次为应用迁移 `0029_native_console`、配置 OIDC 浏览器入口、设置 `CLOUD_MANAGER_NATIVE_CONSOLE_PROFILES` 并升级网关。该环境变量指向私有 JSON 文件，键为凭据引用，值为具有实例读取和创建远程控制台权限的 OpenStack 配置文件路径。每个指定站点的配置增加 `console_proxy_url`，例如 `https://nova-console.example.com/websockify`。Nova 返回的 `vnc_lite.html` 或 `vnc_auto.html` 须与配置的代理位于同一 HTTPS 源和目录。配置以可信管理网端点为准，并确保 Nova 代理、网关和外部观测系统对上游查询参数脱敏。Nova 令牌用于服务端连接，浏览器只使用同源路径及已有会话。 [Nova 远程控制台 API](https://docs.openstack.org/api-ref/compute/#create-remote-console)

在同一个浏览器 HTTPS 源的 `/console-assets/novnc/` 部署经审查、固定版本的 noVNC 静态发行文件，包括 `vnc.html` 及其依赖目录。网关须转发控制台 WebSocket 的 `Upgrade`、`Connection` 与原始 `Origin`，使用 HTTP/1.1 连接 API，空闲超时覆盖授权连接的 5 分钟上限。产品控制台通过 `vnc.html` 的 `path` 设置指定同源流地址。 [noVNC 部署说明](https://novnc.com/noVNC/docs/EMBEDDING.html)

## 腾讯云、阿里云和华为云原生控制台

三家云沿用上面的项目授权端点和同源 noVNC 入口。项目操作者可从本项目拥有的实例发起访问申请。独立审批后，仅原申请人的浏览器会话能消费授权一次。连接前核对账号、地域、实例、凭据代次及云端运行状态。授权撤销、权限变更或会话失效会关闭平台中转。签发链接和令牌只用于 API 到厂商的连接。

浏览器先检查当前项目资格和私有代理配置，预检通过才显示申请表单。提交时服务端再次检查，并在写入事务内核对凭据和归属代次。已批准授权在连接前也复核配置。地域代理关闭时，未消费的批准授权保留原状态，仍可在授权列表查询。预检只读取本地账本和配置，云端状态在实际连接时核验。

三云原生控制台执行实例生命周期管理策略。预检、申请、批准、连接领取及会话期间的复查都会核对模式。实例处于生命周期范围的仅观察或外部管理时，访问请求返回 403。切换到此类模式前，先撤销或结清仍有效的待审批、已批准和使用中授权。撤销后，管理模式接口在中转确认关闭或会话到期前仍返回 409。已撤销授权保留原状态和审计。

运行 `cloud-manager migrate` 应用 `0244_console_management_boundary`。在允许切换生命周期模式前，排空旧版 API 副本上的中转连接并完成 API 升级。

先运行 `cloud-manager migrate` 应用 `0183_priority_cloud_console_grants`。将启用控制台的凭据引用加入 `CLOUD_MANAGER_NATIVE_CONSOLE_PROFILES`。私有配置沿用厂商身份字段，并增加按地域配置的 `console_proxy_urls`。每个值是管理员核实的 HTTPS WebSocket 代理完整地址，包含实际端口和路径，省略查询参数。没有配置的地域无法签发。浏览器侧继续使用同源部署的 noVNC 文件。

| 厂商 | 签发与目标校验 |
| --- | --- |
| 腾讯云 CVM | 使用 `DescribeInstanceVncUrl`，校验返回的 WSS 主机、端口和路径与配置一致。实例须处于运行状态。 [腾讯云签发 API](https://cloud.tencent.com/document/product/213/18150) |
| 阿里云 ECS | 使用 `DescribeInstanceVncUrl`，校验返回地址与配置一致。代理路径可包括厂商返回的末尾斜杠。 [阿里云签发 API](https://www.alibabacloud.com/help/en/ecs/developer-reference/api-ecs-2014-05-26-describeinstancevncurl) |
| 华为云 ECS | 使用经核验 IAM 项目的 `ShowServerRemoteConsole`。返回的 noVNC 查看器须位于配置代理的同一 HTTPS 源和目录。平台使用配置地址和一次性令牌建连。 [华为云签发 API](https://support.huaweicloud.com/api-ecs/ecs_02_0208.html) |

上线前在目标地域核实权限、代理地址、RFB 兼容性和真实交互。回退旧版 API 前，停止三云控制台入口并撤销活动授权。

## AWS EC2 串口控制台访问

AWS 实例使用同一项目授权列表和独立审批。申请者提交本地生成的 OpenSSH RSA 公钥，服务校验 2048 至 4096 位、指数 65537 的公钥并保存 SHA-256 指纹。审批页面显示指纹。原申请人使用批准版本和同一把公钥发放，OpenSSH 公钥注释可任意变更。浏览器使用会话与 CSRF，CLI 和 API 也可使用具有项目执行权限的服务身份。所有访问仍要求实例属于该项目且云账号启用写权限。

先执行迁移 `0030_aws_serial_console` 并升级 API 副本，再向 `CLOUD_MANAGER_NATIVE_CONSOLE_PROFILES` 的凭据映射加入启用串口控制台的 AWS 配置。AWS 私有配置沿用 `credential_ref`、`region`、`role_arn` 和 `external_id`，另加 `serial_console_host`。该字段填厂商表中本地域的 SSH 主机名。站点须先启用 AWS 串口访问，为角色授权读取目标实例，并将 `ec2-instance-connect:SendSerialConsoleSSHPublicKey` 限定到允许的实例 ARN。连接前根据 AWS 公布的主机指纹验证 SSH 主机密钥。 [AWS 串口授权](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/configure-access-to-serial-console.html) · [地域 SSH 主机及指纹](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/connect-to-serial-console.html#serial-console-endpoints)

在资源清单选择 EC2 实例发起申请。批准后由原申请人重新输入同一把公钥，控制台显示 SSH 用户名、主机、端口和建连截止时间。API 使用 `POST /v1/tenants/{tenant}/projects/{project}/console-grants` 申请，在 OpenStack 请求字段基础上填写 `ssh_public_key`。领取使用 `POST /console-grants/{id}/serial-key`，提供授权当前 `If-Match` 及正文 `ssh_public_key`。成功响应的 `grant` 为 `key_sent`，`ssh` 包含 `host`、`username`、`port`、`valid_until` 和厂商请求 ID。

```sh
go run ./cmd/cloud-manager console-grants request-serial tenant-id project-id \
  --account aws-account --region us-east-1 --asset-id i-0123456789abcdef0 \
  --purpose troubleshoot --if-match 1 --idempotency-key serial-ticket-001 --public-key ~/.ssh/serial.pub
go run ./cmd/cloud-manager console-grants approve tenant-id project-id GRANT_ID --if-match 1
go run ./cmd/cloud-manager console-grants activate-serial tenant-id project-id GRANT_ID --if-match 2 --public-key ~/.ssh/serial.pub
ssh -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -i ~/.ssh/serial -p 22 \
  i-0123456789abcdef0.port0@serial-console.ec2-instance-connect.us-east-1.aws
```

发放前再次验证厂商账号与实例、申请人与审批人权限、凭据代次及资源归属版本。远端发放只提交一次，请求超时或未取得可信回执时记录 `dispatch_unknown`，授权保持已使用状态。AWS 公钥可用于 60 秒内建立连接，响应提供从发放请求开始计算的保守截止时间。撤权可阻止发放前的授权消费，AWS 已发放的密钥和已建立的 SSH 会话按厂商生命周期结束。运维可用退场流程和 CloudTrail 核对 AWS 操作。回退旧版 API 前应停用 AWS 串口申请和发放，等待当前发放结束或超时。 [发放 API 与 60 秒期限](https://docs.aws.amazon.com/ec2-instance-connect/latest/APIReference/API_SendSerialConsoleSSHPublicKey.html) · [既有 SSH 会话语义](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/connect-to-serial-console.html)
