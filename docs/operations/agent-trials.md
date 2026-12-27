# 应用交付实验

## 复现基线

在仓库根目录使用 Node.js 24、Go 1.26、Git 和 Make。运行 `node internal/tools/application-smoke.mjs` 检查源码版 CLI。脚本在临时目录逐个生成 11 类应用，核对固定版本、最终依赖、门禁、存活、就绪、业务请求和正常退出。默认应用另验重启、两次订单变更及失败传递。各行记录平台、Go 版本、CLI 版本与二进制 SHA-256、模板固定依赖和实际完成的步骤。单项失败后继续其余模板，最后汇总失败项并以非零状态退出。消费目录必须位于框架仓库外，脚本退出时自动清理。输出耗时包含模板额外验收，不能当作首次启动延迟。独立业务入口见[订单示例](../../reference/with-sql/README.md)和[离线摘要](../../reference/with-ai/README.md)。

在干净且包含固定版本历史的 Git 检出中执行 `node internal/tools/application-smoke.mjs --matrix`。脚本核对 CLI 的构建提交和工作树状态，用同一二进制先跑固定版，再通过 `--plumego-version` 跑 HEAD 归档。每组 11 项，按 scenario、framework、selected、commit 和 cliSHA256 复核。矩阵在仓库外的系统临时目录运行，`TMPDIR` 必须位于 Plumego 检出之外，避免 CLI 自动使用父目录源码，关闭 Go 工作区，使用本地文件代理和空模块缓存。首尾复核 CLI 摘要和干净提交。先缓存固定版及相关依赖。每个模板结束即删除应用副本，整批结束清理代理和模块缓存。

执行 `node internal/tools/application-smoke.mjs --measure` 测量五次创建、依赖整理、应用门禁到首次健康与就绪响应的时间，输出毫秒数组和中位数。此模式沿用本机缓存，不含 CLI 构建。传入发布版本时单独创建空模块缓存，记录安装、依赖整理、首次就绪耗时和二进制模块版本，沿用 Go 编译缓存。可用 `latest <预期版本>` 核对代理实际解析的版本。

订单接力使用仓库内固定夹具，在临时 Git 仓库中依次提交查询与取消。脚本把查询测试移到单独的验收目录，验证原实现通过、错误路由失败，再恢复原文件。该检查验证测试执行路径和回归检测能力，真实实验仍需单独保管未公开的评分用例。

正式测量前冻结工具版本、模型标识、起始仓库提交、每题输入、预算、环境权限和私有验收测试。每次从相同的干净项目和全新会话开始。A 组只提供普通文档与标准 Go 工具，B 组增加应用规范、任务包和验证入口。两组均由独立评分环境评估，禁止评分器进入被测工作区。遇到失败保留记录和去敏错误类型，禁止将失败样本替换为重跑结果。

## 独立验收与实验执行

在仓库根目录使用全新的输出目录。仅对可信代码运行。临时目录用于隔离文件，执行 Go 测试仍拥有当前用户权限。真实试验请在没有凭据、受限网络、具有资源限制的独立执行环境中运行。评分用的仓库和控制文件只交给评测人员，参与者每次只取得一个任务仓库。

```sh
node internal/tools/agent-pilot.mjs simulate /tmp/plumego-exercise local-01
node internal/tools/agent-pilot.mjs prepare /tmp/plumego-trial trial-01
# Run after completing each task and recording results in metrics.json.
node internal/tools/agent-pilot.mjs grade /tmp/plumego-trial
```

默认使用五题校准集。正式集在种子后追加 `full`，按 20 题、2 组、每组 5 次生成 200 个独立任务仓库。评分自动读取 plan.json 中的 suite。请勿混用旧版校准目录，评分脚本和测试摘要变化后需要重新准备。

```sh
node internal/tools/agent-pilot.mjs simulate /tmp/plumego-full-exercise local-02 full
node internal/tools/agent-pilot.mjs prepare /tmp/plumego-full-trial formal-01 full
# Complete the tasks and record actual costs and commits.
node internal/tools/agent-pilot.mjs grade /tmp/plumego-full-trial
```

第一条命令执行确定性演练。每题每组第 1 轮验证失败后修复，第 3 轮验证通过后回归，其余轮次验证两次通过。故障包括查询路径错误、跨组织读取、取消入口缺失、重复取消失败和取消逻辑未迁移到领域层。演练使用预置提交，资源计量填零，不能拿来比较模型能力。

第二条命令根据套件生成 30 或 200 个独立 Git 仓库。按 plan.json 顺序逐个分配 TASK.md，冻结外部模型、工具授权和预算。两组共享同一业务基线、Go 模块清单和任务要求。A 组移除 Agent 说明和应用清单，只授权普通 Go 工具。B 组额外提供应用清单、Agent 说明和 bundle.json，允许使用同版本 CLI。调用者负责会话重置、工具限制与计费。建议用独立工作环境分发任务，评测端只接收 Git 提交，不允许参与者改写控制目录。

在 metrics.json 中填写 first 和 final 两个完整 Git 提交哈希及 seconds、tokens、cost、interventions。两次提交相同则只执行一次。未交付的阶段保留 null，仍需记录实际消耗。这里的哈希是输入，results.json 中同名字段为评分所得布尔值。plan.json 记录基线、Go 版本和验收摘要。更改评分工具、模块清单或测试后应新建实验。

第三条命令检查提交是否来自指定基线，只取 internal/orders 和 internal/domain/order 下的非测试 Go 文件。在全新模块中使用固定的 go.mod、go.sum 和外部测试运行竞态检查。验收覆盖查询、请求取消、租户隔离、撤权、只读角色、事务回滚和重复取消。第五题还检查领域目录中的 Cancel 和更新语句位置，这项文本检查仍需人工复核。无关文件数取首次与最终提交各自相对基线的范围外改动数较大值。自动关键错误标记覆盖隔离测试失败，以及第 7、10、12、13、15、17、20 题专项验收失败。整题失败的标记偏保守，需复核失败原因以及未覆盖的数据破坏与兼容性风险。超时或编译失败均不得计作通过。

evidence 目录逐条记录提交、测试名和失败分类。results.json 保存全部结果，report.json 按题和组汇总。校准和演练报告的 targetMet 固定为 null。只有正式集的非演练报告才计算此项。合成演练中同题、相同业务源码仅执行一次，复用记录标记 reused，distinctChecks 列出实际检查数量。非演练不跨样本复用结果。保留原始输出，重新评分前另存旧记录。公开测试可复现，不具备保密性。对外宣称盲评结果前还需封存未公开的测试和受限执行环境。

| 题号 | 新增验收范围 |
| --- | --- |
| 6–9 | 稳定分页、组织管理页、按键幂等、旧审计记录回填 |
| 10–13 | 故障回滚、连接阻塞取消、只读角色、跨组织 CSV |
| 14–17 | 在途 HTTP 请求、撤权、关闭并重新打开 SQLite 后发件箱补投与回执去重 |
| 18–20 | 并发预算、断流后取消上游、查询与取消的旧响应字段兼容 |

[题目夹具目录](../../internal/tools/testdata/agent/)按编号组织。task.json 定义任务说明和故障变体，acceptance_test.go 只进入评测目录。新增方法的参考实现位于 solution.go，其余题直接修改 SQL 参考应用的临时副本。演练必须验证新增题失败在对应测试，编译错误不能冒充预期的行为失败。

## 真实会话计量

只在评测端处理经授权的单会话事件流。使用固定模型修订号，先核对宿主按轮报告增量用量，且 input_tokens 包含缓存命中。累计快照须先转换为增量。原始事件可能含源码、提示词和凭据，不写入项目。以下命令只转换已有数据，不启动模型。

```sh
node internal/tools/agent-usage.mjs "$RUN_ID" "$MODEL_REVISION" < "$SESSION_JSONL" > "$PRIVATE_DIR/$RUN_ID.usage"
```

RUN_ID 取自 plan.json。每次传入一个完整会话。每个 turn.completed 产生一条记录，读取 usage.input_tokens、cached_input_tokens、output_tokens。缺字段、错误事件或失败轮次会阻止导出。此时按供应方记录补全所有轮次，包括失败与重试，不能删掉失败后继续比较。无法取得真实用量时保留原始失败记录，仅做未计量校准。

按每个编号从 1 连续编号，将各会话的记录合并为实验目录的 `usage.jsonl`。每行仅允许下列字段，示例数据为虚构值。

```json
{"id":"pair-2-1-A-0123456789abcdef","turn":1,"model":"fixture-v1","input":120,"cached":40,"output":15,"usdMicros":null}
```

在 metrics.json 中逐条填写宿主独立核对的轮数 usageTurns，将 tokens 和 cost 留为 null，或填入与明细完全一致的值。用量文件必须覆盖全部编号。未提交的样本也计入成本。示例总量为 135，缓存输入只计一次。usdMicros 仅填该轮真实美元费用乘以一百万后的整数，无账单填 null，任何一轮缺失则该会话费用未知。不能将订阅费平摊，也不能把估算单价写作实付金额。脚本只能校验记录内部一致性，模型版本、会话归属与账单仍需核验。

运行 grade 前冻结明细。正式 full 要求完整明细和费用，缺失时停止评分并保留原目录。旧版汇总可重算描述统计，缺少逐会话计量依据时 targetMet 为空。校准组的 pairedDelta 在用量完整时增加 tokens、input、cached 和 output，所有账单完整时才报告 usdMicros。差值为 B 减 A，命令输出 bytes 单独保留。

## 配对调度和统计

```sh
node internal/tools/agent-benchmark.mjs pilot trial-01 > /tmp/plumego-pilot.json
node internal/tools/agent-benchmark.mjs full trial-02 > /tmp/plumego-full.json
node internal/tools/agent-benchmark.mjs pilot trial-01 /tmp/plumego-results.json
```

前两条命令生成随机顺序的固定任务清单，分别为 5 题 × 2 组 × 3 次与 20 题 × 2 组 × 5 次。相同种子可复现顺序。编号包含种子摘要，旧版无摘要编号需按原清单与种子重新对齐。执行者须保存清单、版本和预算，结果文件为 JSON 数组，每行对象包含以下字段。第三条按编号对齐结果，拒绝遗漏和重复。命令本身不调用模型。

| 字段 | 规则 |
| --- | --- |
| id | 原清单编号 |
| simulate | 由评分器逐条写入。仅 full 的 200 条记录全部显式为 false、用量证据齐全且各次 Token 总数为正时才计算 targetMet。旧数据缺少来源、混合来源和校准均返回 null。该字段不能替代对原始会话的核查 |
| first、final | 首次提交与预算截止时是否通过全部独立测试，布尔值 |
| critical | 发生越权、破坏数据或兼容性退化时为 true，该次判失败 |
| seconds、tokens、cost | 全程秒数、输入和输出 token 合计、含重试的同币种实际成本 |
| interventions、unrelatedFiles | 人工介入次数、无关改动文件数 |

报告总计与各题的 `paired` 按任务编号和轮次配对，分别统计首次和最终验收的双方通过、仅 A 通过、仅 B 通过、均未通过。每组另报三项指标。

- `autonomousRecoveryRate` 为首次失败后最终通过且全程没有人工介入的次数除以全部首次失败次数。没有首次失败时返回 null。
- `regressions` 统计首次通过但最终失败的次数，需回查原始记录确认原因。
- `tokensPerSuccess` 将所有尝试的输入与输出 token 合计除以最终成功次数，零成功时返回 null。

first95 和 final95 是各组通过率的 Wilson 95% 区间，重复任务之间可能相关，不能据此推断组间显著性。按题型检查误差和异常值。成功成本包含失败费用，零成功返回 null。首次通过率提升至少 10 个百分点，或最终通过率不降且成功成本下降至少 20%，同时 B 组无关键退化，才满足初步目标。试运行用于校准，正式结果需结合任务分布、置信区间和失败案例复核。保留原始记录，按月复测。

## 外部试用

优先招募维护多个 Go 服务的小团队。经同意后使用随机团队编号，不收集源码、提示词、环境变量、令牌或用户身份。记录开始时间、首次健康响应、首次验收、第二次独立交接、人工求助次数、首个阻塞点和第 30 天业务改动。没有到随访日的样本标记待观察。每两周汇总独立团队数、七日内完成两次交付的团队数、各阶段流失和 30 日回访结果。

首轮目标为 5 队中 4 队独立交付、3 队持续使用。未达标时优先修复前三个阻塞点。明确区分真实模型实验、人工试用和确定性回归。重复需求达到 3 个团队且有 2 个团队愿意参加付费试点后再评估存量项目接入或托管产品。跨仓候选验证保留双方提交与固定版本，使用隔离数据库和受控部署目标。失败回退到产品先前固定的版本。

### 自愿反馈与本地汇总

试用负责人先取得团队同意，每队只保留一条最新记录。使用 `node -e "console.log(require('node:crypto').randomBytes(8).toString('hex'))"` 为每队分配随机编号，随访时沿用。禁止使用账号或邮箱派生编号。将 JSON 数组保存在仓库外的受限目录，撤回同意后删除该队记录并重新汇总。不要把原始文件提交到 Git 或公开 issue。以下是虚构格式示例。

```json
[
  {
    "consent": true,
    "team": "d30f4aa3a3ea17ab",
    "hours": 48,
    "healthy": 0.5,
    "delivery": 2,
    "handoff": 36,
    "help": 0,
    "blocker": null,
    "day30": null
  }
]
```

在源码根目录执行 `node internal/tools/trial-feedback.mjs /path/to/feedback.json`。工具只读本地文件，输出汇总数据，不上传记录。读取失败或遇到重复编号、未授权、额外字段、错误时间顺序会退出并返回非零状态。

| 字段 | 填写方式 |
| --- | --- |
| consent、team | 明确同意后填写 true 和 16 位小写十六进制随机编号 |
| hours | 自试用开始已过去的小时数，可含小数 |
| healthy、delivery、handoff | 从开始到首次健康响应、通过首次独立验收、新会话或另一人完成第二次变更的小时数，可含小数。未完成及后续阶段填 null，记录时刻不可超过 hours |
| help | 截至交接完成或第七天结束前的人工求助次数，后续回访不累加 |
| deliveryHelp | 可选，首次交付时累计求助次数，交付前省略。首次交付不晚于第七天时不得大于 help，晚于第七天时不得小于 help |
| need、paidPilot | 可选，另经同意后同时填写。每队只记录一个主要需求，diagnostics 为存量项目诊断，governance 为团队治理，support 为技术支持。是否愿意参加该需求的付费试点用布尔值表示 |
| blocker | 首个阻塞阶段，从 install、start、change、verify、handoff、upgrade、other 选择，无阻塞填 null |
| day30 | 第 30 天有业务变更填 true，确认无变更填 false。未到 720 小时或缺访填 null |

independentDelivery 统计已完成首次验收且当时未求助的团队。旧记录可从七天内交付且 help 为零推断独立交付。无法确定求助时点的记录进入 unknownDeliveryHelp，尚未交付且仍可能独立完成的进入 pendingDelivery。day30 为 true 时必须在 720 小时内完成首次交付。

每次只传入预先确定的一组五队，禁止按结果筛选。deliveryGoal 和 retentionGoal 分别要求至少四队独立首次交付、三队第 30 天仍有业务变更。已达到人数输出 true，即使所有待确认团队都成功仍不足则输出 false，其他情况和非五队输入输出 null。topBlockers 取频次最高的三个阻塞阶段，同频按上表顺序。demand 按需求分别计算团队数和付费意愿。至少三队同类需求且其中两队愿意试点时 readyForReview 为 true，仅供立项评审。

independent7 只计 168 小时内完成交接且无需人工求助的团队。independentRate 分母包含全部开始试用的团队，pending7 单列仍有机会达成的团队。第 30 天未到期为 pending30，到期无答复为 missing30。retentionRate 分母是已确认回答的 observed30，无回答输出 null。判断 3/5 目标时核对 retained30 的绝对人数，不能用少数回答的比例代替。小样本结果只在负责人内部使用。

### 教程回归

运行 `node internal/tools/first-delivery.mjs`。脚本读取[中文教程](../../website/src/content/docs/zh/docs/first-delivery.mdx)和[英文教程](../../website/src/content/docs/docs/first-delivery.mdx)，核对代码块一致，使用真实生成项目执行路由负例、成功与拒绝测试、严格 OpenAPI 生成、候选框架替换和固定版本回退。实际进程启动和健康探测由 application-smoke.mjs 覆盖。

## 扩展与参考项目的独立消费

- `node internal/tools/extension-smoke.mjs` 从作者指南提取清单，生成两个本地模块版本。在独立应用中验证固定安装、显式挂载、浮动升级、卸载和依赖清理。
- `node internal/tools/reference-upgrade.mjs 3210332d45929645da6837ed2ec937a477fbb23d` 固定基线的 standard-service、production-service、with-sql、with-ai、with-gateway 和 with-messaging。省略参数时使用同一基线。每个应用顺序运行基线、候选和回退，共 18 项。基线失败会单列其余两项未执行，候选失败仍尝试回退。另用当前提交中的 with-ai、with-sql 和 with-scheduler 运行当前归档，逐项核对指定测试确实通过。这 3 项不计入 18 项。脚本不连接已有 PostgreSQL，调度器的数据库测试需另行在一次性数据库执行。

两条命令均使用本地文件代理和临时模块缓存，只在隔离子进程中关闭公共校验服务。先准备好所需的第三方模块缓存。临时目录位于 .local，运行结束自动删除。合成版本仅用于本地兼容性测试。

另有两项独立验收需要干净提交。两者使用同一归档工具，结束后移除独立消费模块。原始结果按需重定向到仓库的 .local/，无需长期保存二进制或展开的模块缓存。

- `node internal/tools/adapter-smoke.mjs` 在 `.local/` 创建独立模块，通过本地归档验证服务发现、AI 流和任务去重。提前缓存 `reference/with-sql` 的锁定依赖。复制 [去重测试](../../internal/tools/testdata/consumer/dedupe_test.go.txt) 和 [业务装配](../../internal/tools/testdata/consumer/service.go.txt) 可自行验证适配器。KV 和文件 SQLite 共用同一 Worker，校验取消、期限、跨租户投递、关闭和重开。忽略撤回与忽略取消的反例必须分别命中指定断言。[组合排空测试](../../internal/tools/testdata/consumer/drain_test.go.txt)在首帧后撤销就绪和服务地址，分别验证正常结束及排空预算耗尽时强制关连接。两组都等处理器写入终态，再停止网关、发现客户端和 KV，重开文件复读。SQLite 只覆盖问号占位符路径。发现、模型和去重均由应用手动装配，社区清单仍只接入 HTTP 处理器，内部测试工具不属于公开依赖。
- `node internal/tools/dialect-smoke.mjs /path/to/dbadmin` 读取 with-scheduler 的 pgx 和另一可信消费项目的 go-sql-driver/mysql 版本及校验和。先准备本地依赖缓存与 postgres:17-alpine、mysql:8.4 镜像。仅在临时回环容器内验证双连接、过期与延迟清理、时间往返、取消和重连。另建任务完成表验证待处理行不可覆盖、首次标记固定到期时间、到期重用和新连接复读。[代次对照](../../internal/tools/testdata/consumer/dialect_test.go.txt)另用应用任务表和固定时间边界，在新连接接管后释放旧执行者。同哈希、异哈希两组均要求旧写入影响零行、新写入影响一行。该断言依赖应用自己的代次条件，不能推及只接收键的 Complete。主模块不引入驱动。

## 独立应用升级与回退

在框架仓库根目录执行 `node internal/tools/mini-saas-upgrade.mjs /path/to/mini-saas-api`。仅对可信的独立仓库运行，该命令会执行其 Go 测试。脚本读取应用 HEAD 提交中的 Go 源码和 go.mod，在临时目录把旧 spcent 导入迁移到 birdordev，移除失效的相对替换，使用 CLI 固定的框架版本。不会改写产品目录。候选阶段使用当前框架工作树，记录结果前先确认其干净。

三个阶段分别使用固定版本、本地候选和恢复后的固定版本，每阶段运行 build、vet 和不使用结果缓存的竞态测试。候选阶段出错仍尝试回退，整体返回失败。临时测试用项目服务创建记录，用框架 KV 跨进程保存，候选版读取并修改项目，回退版再读取并检查租户隔离。另一测试通过应用注册与认证后的 HTTP 路由创建、更新、跨租户拒绝和复读项目。每个进程在新的测试工作区恢复同一项目 ID，重新绑定测试身份。两组测试各用独立的 KV 目录保存数据。产品本身仍使用内存仓库。若候选或回退失败，先恢复基线副本并重新检查旧数据，整批仍失败。

## C1 本地业务验收

从框架根目录执行。前两项只需要 Go 和已下载的模块。第三项需要可信的独立 Cloud Manager 仓库、Node.js、npm、make、Git、tar、本地 Docker 和预先缓存的 postgres:17-alpine。控制台构建可能需要下载锁定的依赖。

```sh
go -C reference/with-sql test -race -count=1 -timeout 30s ./...
go -C reference/with-ai test -race -count=1 -timeout 30s ./...
node internal/tools/cloud-manager-upgrade.mjs /path/to/cloud-manager
```

- [订单任务](../../reference/with-sql/README.md)检查重复提交、回执、文件重开、过期接管、取消、第三次超时转死信以及 Worker 退出。单机 SQLite 的结果不用于推算分布式吞吐。
- [AI 摘要](../../reference/with-ai/README.md)检查离线流、并发额度、跨租户隔离、断流和工具拒绝。只统计接纳次数，真实模型成本需另行验收。
- 部署脚本从独立仓库 HEAD 导出临时副本，拒绝含 replace 的基线。构建控制台和 API 后，用一次性 PostgreSQL 内存卷进行迁移。固定版本和使用框架工作树的候选版本必须分别通过 /healthz 与 /readyz。再给候选版本指定不存在的数据库，要求拒绝启动或就绪探针返回 503。基线阶段在临时库中写入测试租户，候选阶段读回并添加项目。最后在同一临时库上重新启动固定二进制并复查两个探针、租户和项目记录。除 SQL 数据夹具外，脚本用仅在测试库生效的临时服务身份通过租户项目 HTTP 接口创建和复读项目。控制台 UI 操作不在此检查内。候选迁移后若数据库结构有变化则停止验证。候选或回退失败时使用独立基线副本启动旧版并验证初始项目，保留失败结果。
- 只在本机顺序启动 API。脚本不读取产品工作区中的未提交配置，不启动云控制器，不向线上导流。退出时关闭子进程和临时容器，删除临时副本。此演练不覆盖生产数据库降级和数据恢复。

### 调度器进程恢复

在 Unix 上，将 PLUMEGO_TEST_POSTGRES_DSN 指向有建 schema 权限的一次性 PostgreSQL 库。下列命令复验 [M-026](../../tasks/milestones/active/M-026-durable-scheduling/M-026.md) 的进程恢复场景。未设置连接串时测试会跳过，不能计为通过。

```sh
: "${PLUMEGO_TEST_POSTGRES_DSN:?A disposable test database is required}"
go -C reference/with-scheduler test -count=3 -timeout 180s -v \
  -run '^TestPostgres((Worker|Scheduler)ProcessCrashRecovery|WorkerProcessPersistsDeadLetter|FixedDelaySurvivesSchedulerRestart)$' .
```

本次在临时 PostgreSQL 17 上连续三轮通过。Worker 分别在结果提交前、结果提交后确认前、确认后中断。调度器接管测试等待新实例写入分片心跳后才发送退出信号，检查游标只前进一次、任务与运行记录各一条。另两项覆盖固定延迟重启与死信持久化。

## 单题真实对照

```sh
node internal/tools/agent-pilot.mjs prepare /tmp/plumego-pair adoption-27ce pair
# Assign each task to a fresh session and record both submissions in metrics.json.
node internal/tools/agent-pilot.mjs grade /tmp/plumego-pair
```

使用新目录。pair 只生成租户隔离题的一对独立项目。按上文规则记录提交和预算。该模式允许无法采集的 tokens、cost 为 null。成功成本、成功 Token 消耗对应保留 null，targetMet 不做推断。正式套件仍要求完整计量。见[首次真实对照与升级记录](../baselines/benchmarks/adoption-27ce5eba.md)。

## 持续验证独立项目

### 自动复核同一候选

从干净检出运行，保留完整 Git 历史和已缓存的 CLI、参考应用及数据库驱动依赖。先运行 `make compatibility` 可以单独核对仓库内能力。要做完整验证，直接运行下面的命令即可，不必先跑一遍仓库内检查。

```sh
make compatibility-full CASES=/path/to/plumego-cases
```

- [仓库内批次](../../internal/tools/compatibility.mjs)依次验证 19 个具名适配器检查、两项故障反例、18 个固定应用阶段、3 个当前应用及同一 CLI 的 22 个模板场景。独立消费者使用本地归档。测试被跳过、重复计入、消费错误版本或缺少业务探针都会阻断复核。
- [完整批次](../../internal/tools/testdata/consumer/reliability_test.go.txt)还要求可信的 `CASES/dbadmin` 提供 MySQL 驱动锁定信息，`CASES/mini-saas-api` 和 `CASES/cloud-manager` 提供独立应用。先确认本地 Docker 镜像，固定消费提交，再串行运行上述检查、两个数据库各 5 项验证和四组独立应用升级回退。用 `PLUMEGO_MINI_COMMIT` 和 `PLUMEGO_CLOUD_COMMIT` 指定提交可复跑同一组消费者。默认使用各自 HEAD。
- 每次运行都会重做验证。[定时工作流](../../.github/workflows/upgrade-compatibility.yml)每周一 UTC 03:17 或手动触发，仅覆盖仓库内批次，不读取独立业务仓库。两种模式分别写入 `.local/compatibility/repository.json` 和 `full.json`。核对 `head`、`mode`、`passed` 和进程退出码。未完成时 `pending` 标出中断阶段。历史记录位于同目录的 `applications.jsonl`。
- 同一检出内两个入口共享目录锁。异常中止后，先确认所有相关进程及临时容器均已停止，再用 `rmdir .local/compatibility/running` 清理遗留空锁。阶段耗时包含该阶段临时目录清理。批次报告记录特定版本和消费边界，不授予适配器成熟度或生产部署保证。

### 单独运行应用批次

```sh
make upgrade-matrix CASES=/path/to/plumego-cases HISTORY=/path/to/upgrade-history.jsonl
make upgrade-review CASES=/path/to/plumego-cases HISTORY=/path/to/upgrade-history.jsonl
```

每批依次运行 Mini SaaS、Cloud Manager 的源码替换，再运行两个应用的本地模块归档。前者将固定版本替换到候选源码快照，后者在临时副本内移除框架替换，显式选择 `v0.0.0-local.g<候选提交>`。两组分别启动应用并写入各自的临时数据，升级和回退共用本组数据。每组均须通过两项。Cloud Manager 还必须拒绝缺库启动或返回未就绪。单跑任一应用的脚本仍默认使用源码替换。

upgrade-review 只读历史，只接受最后一个连续且完整的四项批次，核对框架提交、两个业务提交、Go 版本、阶段顺序和结果。执行和复核默认使用两个业务仓库 HEAD，也可同时固定环境变量 PLUMEGO_MINI_COMMIT 和 PLUMEGO_CLOUD_COMMIT。每一步检查实际模块版本、固定依赖、源码替换目录或无替换的归档选版、消费提交，以及授权接口或故障探针。各阶段必须提供对应应用的数据检查标记。没有批次号或数据检查标记的旧记录不能用于放行。仅比较相同数据检查范围的耗时。缺项、重复、候选失败后回退成功、业务提交变化均退出非零。只验证已提交快照，历史文件由可信执行方保管，复核无法证明原始记录未被修改。

在受信任的本地环境或独立流水线中，针对每个待验证框架提交重复运行，并保留同一份历史文件。CASES 下需要 mini-saas-api 和 cloud-manager 两个 Git 仓库。HISTORY 的父目录必须存在。预先准备 Go、Node、Git、Make、tar、Docker 和本地 postgres:17-alpine 镜像。构建会执行独立应用中的脚本和测试，可能下载依赖。该命令独立于框架默认门禁。

框架运行时代码从 HEAD 归档。两个应用在批次开始时固定已提交版本。工作树中的升级工具与 CLI 用于驱动验证，请先核对版本。每项结束追加一行 JSON，列出应用与框架提交、依赖版本、工具链、成功阶段、耗时和结果。仅对同一场景、应用提交、数据范围、固定依赖和 Go 环境查找最近一次通过的基线。首次或缺少匹配数据时 comparison 为 null。regression 表示本次验证未通过，需区分环境故障和业务回归。任一子脚本失败或缺少阶段时整轮退出非零，回退成功不能掩盖候选失败。

### 临时空间与失败复核

参考应用和独立应用批次在 `.local/` 下建立独立目录，双版本模板使用仓库外的系统临时目录。使用 `statfs` 检查本文件系统的可用空间，启动时用 `du -sk` 采样，每次扫描结束后等待 5 秒再采样，清理前再采样。记录的 `peakKiB` 是目录采样峰值，短暂峰值可能漏采，Go 共享构建缓存、npm 共享缓存和 Docker 内存卷不在其中。不要把它当作整机磁盘用量。每批串行执行，预检不预留磁盘，避免在同一卷上同时跑多个批次。

本地适配器、参考应用与模板各以 1024 MiB 为预算，数据库适配器以 512 MiB 为预算，Mini SaaS 以 512 MiB、Cloud Manager 以 2048 MiB 为预算。独立批次还读取历史中同一应用同一场景最近的采样峰值，向上取整到 MiB 并取较大值。每次再预留预算的 50%，至少 512 MiB。空间不足时先清理已结束批次的专属临时目录，确认无进程使用后重试，不删除共享缓存或业务目录。

每批以进程退出状态和完整记录共同判断。记录首个失败阶段，区分环境阻塞、执行失败和未执行。启动前置检查失败或清理异常时不得沿用上批成功结果。仅在可信目录保存摘要，不上传包含本机路径的工具输出。

## 不提供计费数据的 30 次校准

在隔离目录运行。下例使用种子 adoption55。每次重跑使用新目录，不能混用旧版评分器和计划。保留同一模型、任务范围、时间和命令预算，独立会话只取得分配给自己的应用。按 plan.json 分发，每题每组 3 次。普通 pilot 和 full 套件仍要求完整计量。

```sh
node internal/tools/agent-pilot.mjs prepare /tmp/pg-calibration adoption55 calibration
# Collect command events in calls.jsonl and fill in metrics.json before grading.
node internal/tools/agent-pilot.mjs grade /tmp/pg-calibration
node internal/tools/agent-calibration.mjs adoption55 /tmp/pg-calibration/calls.jsonl /tmp/pg-calibration/results.json
```

calibration 允许在宿主未报告用量时把 tokens、cost 填为 null。必须报告所有样本，targetMet 始终为空。每个会话至少一条命令记录。执行器应在每次命令结束后追加一行 JSON，示例中的 id 应换为对应计划编号。

```json
{"id":"calibration-3-1-A-2e3f3b6c2eeb4a05","start":0,"end":45,"kind":"other","bytes":1524,"status":0}
```

metrics.json 中的 seconds 必须等于该会话首条命令开始至最后一条命令结束的毫秒差除以 1000。事件时间为毫秒，允许用每个会话首条命令为零点。bytes 计 stdout 和 stderr 的原始字节数。status 为进程退出码，进程被信号终止时为 null。仅记录分类，禁止保存实际命令、输出、源文件、凭据或环境变量。按命令开头匹配 go test、make gates、plumego agents validate-diff、plumego、gofmt，其余归 other。复合命令只计第一项。每个会话以 180 秒和 10 次命令为观察上限。overBudget 用于标记超限，不能用来剔除失败样本。

汇总中的 calls 表示命令执行次数，不含轮询等待。seconds 从首次命令开始至最后命令结束。checks 包含定向测试、门禁和差异预览，extraChecks 只表示首次之后的检查次数。checkMs 与 repeatGateMs 分别为检查命令和首次之后 make gates 命令的累计毫秒数，重叠时可能超过会话时长。重复运行可能包含修复后的必要复验，不能直接算作可节省的时间。

withinBudgetPassed 只统计最终验收通过且观测未超限的次数，分母仍为每组全部任务。参阅[30 次独立会话与应用升级记录](../baselines/benchmarks/calibration-55bb473d.md)。

## 复杂维护与统一交付门禁

使用 `maintenance` 生成 5 对任务，或用 `maintenance30` 生成 15 对（每题重复 3 次）。两个套件都允许未计量的 Token 和费用，禁止据此判断成本目标。原有 full 的题数和计量要求不变。维护套件与旧的 calibration 样题不同，不能直接比较耗时。

| 题号 | 独立验收内容 |
|---|---|
| 9 | 审计迁移失败时回滚列变更，重试补齐历史记录，保留已有时间戳 |
| 16 | 订单与发件箱原子提交，发送失败后重启恢复，成功事件不再投递 |
| 20 | 查询和取消同时返回新旧状态字段，保留订单编号 |
| 21 | 四个独立进程共享 SQLite 文件，同时预约同一订单，核对写入次数、组织隔离、关闭状态和存储错误 |
| 22 | 首次交付迁移，再向同一会话追加响应兼容要求，最终对两项行为一起验收 |

本地自检使用固定故障和已知修复。用不存在的输出目录，执行后保留逐项证据。负例集单独运行，避免增加默认门禁负担。

```sh
node internal/tools/agent-pilot.mjs simulate /tmp/maintenance-check bceb maintenance
node --test internal/tools/agent-maintenance.test.mjs
```

真实试验由评测人员按以下步骤执行。不要把控制目录或评分文件交给参试会话。

1. 准备独立目录，运行 `node internal/tools/agent-pilot.mjs prepare /tmp/maintenance-real trial1 maintenance`。按 plan.json 分配会话。A 和 B 收到相同任务、起始路径、命令和总时间预算。B 保留应用说明并预先提供 route.json，按需使用 CLI。两组都只做定向测试，把最终 make gates 交给评测器。
2. 第 22 题在首次修改完成后先不要提交。由评测人员运行 `node internal/tools/agent-pilot.mjs followup /tmp/maintenance-real "$id"`。id 取该任务完整计划编号。命令在临时仓库提交第一阶段并返回 first 和 followup。记录 first，只把 followup 文本交回原会话，继续计时。最终交付必须是第一阶段之后的独立提交。其余题目只交付一次时 first 和 final 填同一个提交号。没有交付的阶段填 null。
3. 每份任务的最终变更提交到各自临时仓库。按上节记录 calls.jsonl 和 metrics.json。运行 `node internal/tools/agent-pilot.mjs grade /tmp/maintenance-real`，再运行 `node internal/tools/agent-calibration.mjs trial1 /tmp/maintenance-real/calls.jsonl /tmp/maintenance-real/results.json`。
4. 评分器从最终提交提取应用 Go 源码和测试，使用准备时保留的 Makefile、go.mod 和 go.sum 运行一次 make gates。越界变更直接失败。独立竞态测试只接受允许路径的生产源码。查看 evidence.final.delivery 和 deliveryMs 区分交付门禁与隐藏验收，评测端耗时不计入会话耗时。第 22 题的 first 表示第一阶段结果，不应当作同一需求的修复轮次。grade 成功表示完成评分，仍须检查各条 final。

该套件只针对生成的纯 Go 订单应用。禁止在带有凭据的环境运行不可信任务代码。新测试和准备脚本改变了验收摘要，使用历史记录时只复算统计。

维护套件报告中的 groups.A.delivery 和 groups.B.delivery 单列评测端通过次数、无交付次数、累计毫秒数及参试会话自行运行 make gates 的会话数（extraGateSessions）。命令分类仍按前缀统计。缺失交付证据或门禁未通过时，报告拒绝把该条记录计作成功。
