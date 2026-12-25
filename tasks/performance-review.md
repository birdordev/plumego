# Plumego 性能审查与优化顺序

2026-12-25 · 本地提交 `9df1546a0` · Go 1.26.0 · macOS arm64 · Apple M1 Pro · 32 GiB

先解决路由缓存对请求行的保留，再校准比较基准，随后优化小响应压缩策略和高基数路由。普通热路径已经很短，当前看不到足够收益去改写核心 Handler 或放弃标准库兼容性。本文仅覆盖所测路径，所有预算都是验收建议。此段为实施前评估，后续结果见下文。

## 实施结果

以下结论基于 `9df1546a0` 与本轮工作树的[交错样本](../docs/evidence/benchmarks/performance-9df1546a.json)。同一台机器、同一份测量代码，4 P，250 ms，10 对，每轮交换执行顺序。耗时为各组中位数，变化按每对候选与基线的比值取中位数。各列独立计算。

| 路径 | 基线 ns/op | 候选 ns/op | 配对变化 | allocs/op |
|---|---:|---:|---:|---:|
| 固定 ID | 171.1 | 170.6 | −0.1% | 2 → 2 |
| 4096 个 ID 轮换 | 718.8 | 571.4 | −20.4% | 3 → 3 |
| 90% 热集合、10% 扫描 | 376.8 | 283.2 | −23.1% | 2 → 2 |
| 请求 ID + 路由 + JSON | 1,450 | 1,369 | −6.9% | 23 → 21 |
| 超时 + 请求 ID 链 | 8,363.5 | 8,328.5 | −1.2% | 43 → 40 |
| gzip + 请求 ID 链 | 22,708 | 22,807.5 | +0.4% | 44 → 41 |

- **所有权**。仅在缓存准入后独立保存方法、路径和参数。五次原始请求组存活堆增量中位数为 46,136 B，满足 256 KiB 目标。轮换场景每次分配字节中位数由 776.5 增至 785，额外分配换取更低的长期保留。覆盖 HEAD、通配符、转义、自定义方法、内联容量外参数及清理后的上下文。
- **竞争**。冻结缓存满载后由原子槽筛选重复访问，仅获准入的动态路径再请求写锁。清理时替换筛选器，保持全局容量与 FIFO。过滤是近似策略，哈希碰撞仍会影响命中率。独立 4096 ID 的 mutex 采样仍有写锁等待，不能推断任意工作负载都能线性扩展。
- **测量**。跨框架规模组用具体 URI 校验资源与参数，分别测请求构造和纯分发。[100、500 路由各跑五轮](../docs/evidence/benchmarks/scale-9df1546a.json)，检查不同 ID 和不存在的资源。响应另有 BenchmarkWriteResponseIsolated，仅构造一次请求，每轮重置记录器并校验结果。
- **压缩**。[矩阵](../middleware/compression/matrix_test.go)覆盖 5 种大小、两种内容、1 或 8 次写入、gzip 或原样输出、1 或 4 P，[各十次原始数据](../docs/evidence/benchmarks/matrix-9df1546a.json)。4 P 单次写入的 64 B 低重复样本从 64 B 增至 88 B，耗时中位数从 476 增至 9,135 ns/op。同样大小的重复样本压至 27 B。按[端点选择](../middleware/compression/README.md#selecting-endpoints)，保持现有默认值和公开配置。
- **其他热路径**。请求 ID 中间件直接使用已经校验的 ID，保留公开入口的独立校验。缓冲响应内嵌 bytes.Buffer，减少超时及压缩链分配，保持晚返回时的隔离。没有证据证明超时或压缩链耗时明显改善。指标收集器的普通互斥锁试验与原实现的中位耗时差异不到 1%，已撤回。保留精确快照与并发基准。
- **持续验证**。以下命令离线编译两棵源码树，输出逐轮 JSON。比较使用相同的探针文件，基线需使用相同模块路径并具备对应 API。带 benchmark 标签的拉取请求另跑对照任务并上传结果。普通 gates 仅检查计量规则。热命中上限为 2 次分配和 5% 耗时退化，其他场景使用 20% 退化预警线，存活堆中位增量必须小于 256 KiB。超线返回非零，需检查机器负载和完整样本。此次优化的 20% 提速目标只用于本次验收。

```sh
base=$(mktemp -d)
git archive 9df1546a0 | tar -x -C "$base"
make performance BASE_DIR="$base" > performance.json
GOMAXPROCS=4 GATE_TIMING=1 make gates > gates.log 2>&1
```

开启分项计时后，边界子检查、各参考模块的 vet 和 test、CLI 静态检查和两组竞态测试分别输出 JSON 行。ms 为子命令耗时，passed 和 cached 来自 Go 成功包行，不统计构建缓存。Node 计时进程的启动开销会计入外层阶段。门禁总耗时应在同一计时模式比较。历史记录与本轮只有少数样本，不能断言 P95 已下降。

本轮开启计时，根与参考应用 157 秒，CLI 36 秒。根竞态 45 秒，参考应用测试 44 秒，CLI 服务组 22.6 秒。稳定覆盖率 95.7%。

默认 make validate-diff 复验通过，根与参考应用用时 96.742 秒，CLI 用时 32.01 秒。两次验证的缓存和计时模式不同。

候选版本另跑 5 轮，250 ms，按 1 / 4 / 8 P 排列，固定 ID 为 199.1 / 165.5 / 183.0 ns/op，轮换 ID 为 576.1 / 526.9 / 485.7 ns/op，混合为 302.8 / 261.0 / 272.4 ns/op。独立回环复测完成 30 万个计时请求。下表为每轮分位数的中位数，单位 μs。与基线分时运行，不能归因于单个改动。

| 链 | 单并发 P50 / P95 / P99 | 8 并发 P50 / P95 / P99 |
|---|---|---|
| 默认 ID | 131 / 253 / 572 | 311 / 444 / 815 |
| 超时 + ID | 128 / 185 / 279 | 317 / 581 / 935 |
| gzip + ID | 147 / 232 / 523 | 306 / 505 / 795 |

## 1. 基线首要问题是请求结束后仍留在堆上的数据

用 `http.ReadRequest` 解析 100 个 HTTP/1.1 请求，路径均为不同的短 ID，每个查询参数包含 64 KiB 合成数据。路由冻结，容量 100，返回 204。填充前后各执行两次 GC，保持路由存活，记录进程 HeapAlloc 增量。以下为五次中位数。

| 送入路由前的控制变量 | 存活堆增量 |
|---|---:|
| 原始请求 | 7,416,264 B |
| 只独立复制 Method | 7,416,936 B |
| 只独立复制 URL.Path | 7,417,640 B |
| 同时独立复制 Method 和 URL.Path | 45,960 B |

基线的[缓存写入](../router/cache.go#L67)已复制 key.path，但 key.method、[匹配结果中的方法](../router/dispatch.go#L302)和[路径参数](../router/matcher.go#L26)仍可引用原请求行的底层字符串。[分段](../router/pool.go#L60)和[参数存储](../contract/context_core.go#L45)保留字符串切片。Go 1.26 的 net/http 在 parseRequestLine 中用 strings.Cut 拆分请求行。短路径满足 1024 字节准入限制，查询串虽未进入匹配逻辑，却能随底层字符串一起存活。

这是一种随缓存占用持续的内存保留。缓存条数有上限，淘汰后仍要等持有上下文的读者释放引用。不能从该实验推断无界泄漏、正常流量的内存规模或数据外泄。两次复制只用于定位成因，不能直接拿每请求复制当成上线方案。

建议仅在真正发布缓存项时建立独立所有权。优先复用常量方法名，检查自定义方法和匹配结果中的所有引用。对参数值考虑只为获准入的结果构造紧凑快照，或在检测到过大请求行时跳过写入。后者不能覆盖所有手工构造的 Request，还需评估对热集合的影响。不要在准入判断前复制所有路径，也不要归还仍被上下文引用的结构体。

## 2. 哪些操作最耗时

同机串行运行不同基准，默认 GOMAXPROCS=4。五轮分别计算各列中位数。附录的微基准复用输入并清空输出，校验状态码和非空正文，只统计写入字节数。实际网络另测。各行可比较整条链，差值包含组件间交互。

| 处理链 | ns/op 中位数（范围） | B/op | allocs/op | 正文 B |
|---|---:|---:|---:|---:|
| contract.WriteResponse，单字段 map | 446（425–463） | 144 | 5 | 25 |
| 冻结路由 + JSON | 624（589–624） | 512 | 7 | 25 |
| 再加默认请求 ID | 1,854（1,747–2,287） | 1,537 | 23 | 53 |
| 请求 ID 仅写上下文与响应头 | 1,276（1,222–1,348） | 1,089 | 18 | 53 |
| 默认 ID 链外包 5 秒超时，正常返回 | 10,129（9,949–10,284） | 3,638 | 43 | 53 |
| 默认 ID 链外包 gzip，客户端接受压缩 | 27,737（23,778–28,175） | 2,842 | 44 | 77 |

- **压缩**。[gzip 中间件](../middleware/compression/gzip.go#L176)已复用压缩器。单独 CPU 采样中 flate 的 reset 自身占 46.61%。53 B 在该样本中压缩后增长约 45%。先按端点实测排除固定微小响应，验证代理层是否已压缩。测量 64 B 至 256 KiB、重复文本与低重复内容、单次写入和分块写入，再决定是否需要显式阈值。已有 MaxBufferBytes 是上限。不要以首个 Write 大小猜总长。
- **超时**。[正常路径](../middleware/timeout/timeout.go#L113)也要建立定时器、独立执行、隔离响应头和回放缓冲。先查实际服务是否存在重复的同类超时包装。保留慢调用的取消、预算与提交保护。验证晚返回、panic、超限和客户端断开后再考虑缓冲复用。仅设置 context 截止时间无法等价替代响应隔离。
- **请求 ID**。只从上下文读取规范 ID 的应用可评估 [WithRequestHeader(false)](../middleware/requestid/request_id.go#L28)，本样本减少 448 B 和 5 次分配。该选项保留原始请求头，依赖重写后请求头的下游不能直接开启。[生成与附加](../middleware/requestid/helpers.go#L23)多次借助临时 context 校验 ID，值得按已有、缺失、无效三种输入拆测。保留统一校验、头隔离和拒绝行为。

## 3. 并发扩展性

每个 worker 循环使用预建请求并核对参数，热路径共用一个 ID，轮换组在 4096 个等长 ID 上错开起点。指标组共享一个收集器并核对总数。RunParallel 的 ns/op 为墙钟耗时除以完成量，数值越低总吞吐越高。

| 场景 | 1 P | 4 P | 8 P | 4 P 分配 |
|---|---:|---:|---:|---:|
| 冻结路由，固定 ID | 221.8 | 166.2 | 187.2 | 368 B/op |
| 冻结路由，轮换 ID | 728.9 | 804.5 | 778.1 | 777 B/op |
| BaseMetricsCollector.ObserveHTTP | 21.96 | 89.72 | 96.32 | 0 B/op |

- 轮换组在 4 P 下为固定组的约 4.8 倍。独立采样显示 [storeMatch](../router/cache.go#L59) 的调用栈占 mutex 累计等待的 97.06%，[newMatchResult](../router/matcher.go#L26) 占分配字节采样的 50.94%。即使拒绝首次准入，仍先取排他锁。优先比较单次访问流量绕过写入和现有策略，随后再评估分片。分片可能改变全局 FIFO 与容量分布。测试需包含热点夹杂扫描流量。
- 固定组的分配采样主要为 Request.WithContext 和 context.WithValue，分别占 87.39% 和 12.51%。[请求上下文发布](../router/dispatch.go#L333)支撑外层观察和参数隔离。不要原地修改调用方的 Request。现有 core 静态请求中位数 175.3 ns/op，参数请求 146.3 ns/op，均为 368 B、2 次分配。单凭这些值没有理由重写 [handlerFast](../core/http_handler.go)。
- [指标写入](../metrics/collector.go#L146)共享锁，4 P 采样中 record 调用栈占 mutex 等待的 98.80%。绝对开销仍小，等业务剖析确认后再测试分片计数。要保留统计快照、Clear、饱和和错误计数的一致性。互斥等待占比的分母是采样到的等待时间，不能换算成 CPU 占比或预期提速。

## 4. HTTP 回环复核

单进程的 HTTP/1.1 客户端与服务端共享 4 P，使用长连接。每组每轮丢弃前 100 次，计时 10,000 次，五轮轮换处理链顺序，共 300,000 次计时请求。客户端显式接受 gzip，读完整个响应，不解压。以下为每轮分位数的中位数，单位 μs，最后一列为各轮 P99 范围。

| 并发 | 处理链 | P50 | P95 | P99 | P99 范围 |
|---:|---|---:|---:|---:|---:|
| 1 | 默认 ID | 147 | 318 | 662 | 516–1,430 |
| 1 | 超时 + ID | 171 | 450 | 1,248 | 396–1,889 |
| 1 | gzip + ID | 180 | 386 | 963 | 738–1,494 |
| 8 | 默认 ID | 308 | 623 | 2,001 | 830–3,270 |
| 8 | 超时 + ID | 312 | 873 | 1,661 | 901–2,872 |
| 8 | gzip + ID | 318 | 767 | 1,533 | 783–2,222 |

单并发 gzip 相比默认 ID 链的 P50 高约 34 μs。8 并发下 P99 范围大幅重叠，无法确认哪条链尾延迟更低。微基准的差距不会按相同比例转化为用户体验。回环包含客户端建请求、传输与调度，未覆盖 TLS、数据库、代理、跨机网络和慢客户端。闭环压测会在服务变慢时降低发压速度。生产验收还需要独立发压端按固定到达率报告排队、超时、拒绝和成功吞吐。

## 5. 基准和工程门禁

[横向基准](../reference/benchmark/router_bench_test.go#L195)把注册模式原样传作请求地址，Chi 分支也使用 `:id`，应改为各框架原生模式和相同的具体请求值，例如 `/items/42`。核对提取的参数和命中的资源，避免把静态匹配计入动态匹配。分别报告冻结与可变路由、热集与轮换集、纯分发与含请求构造两类结果。当前顺序组每次建请求和记录器，并行组复用请求。旧版[对比结论](../docs/evidence/benchmarks/README.md)不可直接用于当前版本选型。

[响应基准](../contract/write_bench_test.go#L10)含请求和记录器创建，WriteResponse 为 2,122 ns/op、6,247 B/op、22 次分配。上表相同数据的纯处理路径 446 ns/op。两个口径都可保留，不能相减后当成代码优化收益。仅 Reset Body 也不会清除 ResponseRecorder 的响应头提交状态。建议加负向验证，避免错误路径意外变快。现有 [CI](../.github/workflows/quality-gates.yml#L173) 仅对带 benchmark 标签的拉取请求执行对比，建议另存原始样本并做基线与候选交错复跑。

[上轮门禁记录](agent-first-product-plan.md)为 187 秒与 137 秒，期间夹具和缓存状态变化，未做同提交对照。[Makefile](../Makefile)中边界检查串行启动多个 go run，参考模块各跑 vet 和 test，CLI 分两次运行竞态套件。上轮复测中边界检查 12 秒、工具测试 23 秒、CLI 49 秒，其中 commands 两次为 16.666 和 22.394 秒。先拆分计时到单个子检查和构建，记录 Go 缓存、并发、命中与失败，分别做至少 10 轮预热和独立空构建缓存实验。先看中位数和全范围，扩到至少 30 轮再报告探索性 P95。仅在输入完全等价时复用构建，不取消竞态、覆盖率或独立模块检查。Agent 验收端时间与自主操作耗时分开，缺失账单继续留空。

## 6. 原定实施顺序与退出条件

以下四项可独立回滚。编号对应[稳定模块质量检查表](../docs/operations/agent-code-quality-rules.md#9-stable-module-quality-checklist)。修改 Go 前先执行 `make fmt`。候选与基线固定 Go 版本、硬件、并发和输入，交错测试至少 10 对。单次波动超过目标收益时延长采样，差异无法稳定复现则不合并复杂优化。任何行为回归都阻止合并。

### 当前 · router 缓存持有的字符串（6、32、34、35、37、45、48）

- 目标：阻断大查询串随短路由入缓存。
- 范围：准入后的方法、键及参数所有权；覆盖自定义方法、HEAD、通配符、转义、溢出参数、淘汰后仍可读的上下文。
- 不涉及：改变匹配优先级、容量、公开 API 或每请求强制复制。
- 文件：`router/{cache,dispatch,matcher,cache_test,router_bench_test}.go`。
- 验证：`go test -race ./router`、附录 TestRetain、`make validate-diff`。
- 文档：记录前后存活堆及命中分配。
- 完成条件：建议原始组中位增量低于 256 KiB，热命中不超过 2 次分配，冷热匹配结果一致。用确定性的引用归属测试守回归，绝对堆阈值只作受控实验目标。

### 排队 1 · reference/benchmark 校正规模对比（45、48、52）

- 目标：所有框架匹配相同资源并返回相同参数。
- 范围：具体 URI、独立注册语法、不同 ID 和错路由反例，拆分请求创建与纯分发。
- 不涉及：修改路由实现或覆盖历史原始结果。
- 文件：`reference/benchmark/router_bench_test.go`、`reference/benchmark/README.md`、`docs/evidence/benchmarks/README.md`。
- 验证：`go -C reference/benchmark test ./...`、`go -C reference/benchmark test -run '^$' -bench Router -benchmem -count=5`。
- 文档：注明冻结、请求创建、并发和版本，删除无证据支持的因果解释。
- 完成条件：100 和 500 路由的全部框架通过相同断言，故意错配能失败，两个计时口径独立存档。

### 排队 2 · middleware/compression 寻找压缩收益拐点（20、23、24、39、48）

- 目标：识别额外 CPU 与流量都增加的响应类型。
- 范围：先完成大小、内容、分块、并发矩阵和端点选用建议。
- 不涉及：变更默认行为、增加配置字段或扩大压缩器池。
- 文件：`middleware/compression/{compression_bench_test,gzip_test}.go`、`middleware/compression/README.md`。
- 验证：`go test -race ./middleware/compression`、`go test -run '^$' -bench Compression -benchmem -count=10 ./middleware/compression`、`make validate-diff`。
- 文档：记录压缩率、CPU、正文大小和适用范围。
- 完成条件：校验解压后内容、Vary、HEAD、304、Range、SSE 和 Flush。确认现有路由挂载方式能避开无收益端点，再独立评估阈值设计。

### 排队 3 · router 减少高基数写锁竞争（32、34、35、37、47、48）

- 目标：减轻单次使用 ID 对共享缓存的影响。
- 范围：对照现有策略和候选实现，测固定、轮换、热点叠加扫描及 1/4/8 P。
- 不涉及：放松冻结、清理、FIFO、容量和上下文生命周期约束。
- 文件：`router/{cache,dispatch,cache_test,router_bench_test}.go`。
- 验证：`go test -race ./router`、附录 BenchmarkDispatch 及 mutex 采样、`make validate-diff`。
- 文档：记录各组收益、退化与缓存语义。
- 完成条件：建议 4 P 轮换组 ns/op 降低至少 20%，固定热路径退化不超过 5%，不增加热命中分配，保留上一项缓存内存边界。若只能通过更改语义达标，停止该方案。

后续按实际服务剖析决定是否处理请求 ID、超时和指标。存储侧现有单键读为 61.52 ns/op，单键并发一次写加一次读为 446.8 ns/op。两者都使用 5 B 值，不能推及大对象、多键和过期回收。补测不同读写比、TTL 集中到期、日志慢写和真实数据库调用后再排序，保留 [MemoryCache](../store/cache/memory.go#L189) 的读写复制隔离。

## 复现实验

在仓库根目录执行。首段复制[独立测量代码](../internal/tools/testdata/performance/review_test.go)，不向默认门禁添加负载。TestRetain 输出原始字节，TestLoop 输出纳秒。采样单独运行，避免与计时组混用。pprof 的分配统计包括初始化。

```sh
export GOMAXPROCS=4 GOPROXY=off
d=$(mktemp -d)
cp internal/tools/testdata/performance/review_test.go "$d/review_test.go"
go test -c -o "$d/review.test" "$d/review_test.go"
"$d/review.test" -test.v -test.run '^TestRetain$' -test.count=5
"$d/review.test" -test.v -test.run '^TestLoop$'
"$d/review.test" -test.run '^$' -test.bench 'Dispatch|Observe' -test.cpu=1,4,8 -test.benchmem -test.benchtime=350ms -test.count=5
"$d/review.test" -test.run '^$' -test.bench Chain -test.benchmem -test.benchtime=350ms -test.count=5
for name in Dispatch/4096 Dispatch/1 Chain/Timeout Chain/Gzip Observe; do
  file="$d/${name##*/}"
  "$d/review.test" -test.run '^$' -test.bench "^Benchmark${name}$" -test.benchtime=2s \
    -test.cpuprofile="$file.cpu" -test.memprofile="$file.mem" \
    -test.mutexprofile="$file.mutex" -test.mutexprofilefraction=20
done
go tool pprof -top -alloc_space "$d/review.test" "$d/4096.mem"
go tool pprof -top "$d/review.test" "$d/4096.mutex"
go tool pprof -top "$d/review.test" "$d/Gzip.cpu"
go test -p 1 -run '^$' -bench '^(BenchmarkAppServeHTTP.*|BenchmarkOpt(StaticRoute|SingleParam|ParamRoute|ParallelParam|ParallelStatic)|BenchmarkRouteCachePathLength|BenchmarkWrite(Response|Error|JSONDirect)|BenchmarkBaseCollectorObserveHTTP|BenchmarkTimeoutOverheadShort|BenchmarkRequestIDMiddleware|BenchmarkMemoryCacheGet(SetParallel)?|BenchmarkCompressionEnabled)$' -benchmem -benchtime=300ms -count=5 ./router ./core ./contract ./metrics ./middleware/timeout ./middleware/requestid ./store/cache ./middleware/compression
```
