# Plumego 性能审查与优化顺序

2026-12-25 · 本地提交 `9df1546a0` · Go 1.26.0 · macOS arm64 · Apple M1 Pro · 32 GiB

先解决路由缓存对请求行的保留，再校准比较基准，随后优化小响应压缩策略和高基数路由。普通热路径已经很短，当前看不到足够收益去改写核心 Handler 或放弃标准库兼容性。本文仅覆盖所测路径，所有预算都是验收建议。此段为实施前评估，后续结果见下文。

## Gzip 成本与固定速率尾延迟

[完整测量](../docs/evidence/benchmarks/gzip-tail-529ded397.json)包含 32 组压缩矩阵和四组四轮配对 HTTP 数据。基线使用下文并发优化后的工作区，尚未单独提交。前三组试验调整 [Gzip](../middleware/compression/gzip.go) 的级别选择和压缩器复用，最后一组仅调整响应头复制。此处按稳定模块清单 26、29、32、35、39、47、48 核对响应所有权、并发、容量和测量。

### 压缩级别

Go 1.26.0，Apple M1 Pro，每项三次，每次 100 ms。下表为已预热的标准库压缩器一次重置、写入和关闭的中位耗时（μs）与编码后字节数，不含 HTTP 头。重复数据是循环的八个字符，随机数据由固定种子的 PCG 生成。

| 内容 | 1 级 | 3 级 | 6 级（默认） | 9 级 |
|---|---:|---:|---:|---:|
| 重复 64 B | 2.8 / 62 | 20.6 / 34 | 25.1 / 34 | 21.4 / 34 |
| 重复 4 KiB | 9.4 / 71 | 21.5 / 71 | 25.2 / 53 | 24.0 / 53 |
| 随机 4 KiB | 37.3 / 4124 | 74.0 / 4124 | 79.8 / 4124 | 80.9 / 4124 |
| 重复 16 KiB | 16.9 / 137 | 35.6 / 137 | 58.8 / 71 | 57.6 / 71 |
| 重复 256 KiB | 209.6 / 1512 | 204.9 / 1447 | 566.1 / 428 | 877.1 / 428 |

已撤回的实验版仅在唯一的 Content-Length 与首次非空写入字节数一致、且处于 512 B 至 16 KiB 闭区间时使用 1 级。下限用于避开微小响应，上限用于控制额外带宽，均为工程取舍。未声明长度、正常分块写入和大响应保持默认级别。两个级别不混用压缩器。默认级别保留四个空闲流，快速级别使用中间件内独立的 sync.Pool，允许 GC 回收，无硬容量上限。响应解压值、协商、流式输出和绕过条件保持一致。上轮未声明长度的场景不会命中这条优化。

### 开环测量

[探针](../internal/tools/testdata/performance/tail/main.go)在本机创建独立客户端和服务端进程，每个进程 4 P。服务端为 Gzip、Timeout、请求 ID 和已声明长度的 4 KiB 重复文本。客户端串行预热 100 次，再按绝对时刻调度 10000 次。计时从计划到达至读完、解压并校验，包含发压端排队。吞吐按成功数除以计划窗口与实际耗时的较大者。每对交替先后顺序，百分比为四个同轮比值的中位数。P99.9 每轮仅有约十个尾部观测。

实验版每秒 1500 次、在途上限 256 时，基线和候选分别丢弃 2340、2185 次。每秒 800 次、同上限时分别丢弃 95、0 次。每组每侧共计划 40000 次，丢弃表示客户端并发槽已满。两组均保留失败轮次且不计算延迟收益。

提高至 512 个在途请求后，800 次/秒的实验版对照无丢弃，但四轮 P99 均变慢，配对 P95、P99、P99.9 分别增加 63.2%、78.6%、99.3%。发压延迟 P99 中位数也从 1.06 ms 上升到 12.85 ms，难以归因。服务端结束时堆从 4.86 MB 增至 7.97 MB，强制两次 GC 后从 3.16 MB 降至 0.97 MB。单次压缩节省的时间未转化为可信的端到端收益，因此撤回了级别切换与第二个池。

### 最终实现

[CopyHeaders](../internal/httputil/http_response.go)按所有值的总数一次分配，各字段切片容量限制为自身长度。外层字段仍保留，多值与空值按原语义复制。追加值不能覆盖相邻字段。减少分配的代价是多遍历一次头部，单独持有某个字段的切片可能延长其他字段值的生命周期。默认压缩级别、四个空闲流的上限以及压缩协商均未修改。

每秒 800 次、最多 512 个在途请求的最终对照中，80000 次请求全部完成。每次压缩正文仍为 53 字节。下表先列两侧各自中位数，再列同轮比值的中位数。

| 指标 | 基线 | 最终版 | 配对变化 |
|---|---:|---:|---:|
| P95 | 19.55 ms | 10.08 ms | −25.3% |
| P99 | 44.28 ms | 29.48 ms | −15.0% |
| P99.9 | 69.26 ms | 38.80 ms | −25.8% |
| 成功吞吐 | 800/s | 800/s | 0% |
| 发压延迟 P99 | 4.97 ms | 2.38 ms | −45.8% |

P99 四轮中三轮改善。两进程仍共享一台高负载主机，发压延迟本身变化明显。该结果用于记录对照，不能将整段延迟变化归因于分配减少，也未测得饱和吞吐。

服务端每轮累计分配中位数 70.67 → 70.39 MB，结束堆 4.67 → 5.15 MB，两次强制 GC 后堆 3.83 → 3.48 MB。两次 GC 均在计时结束后进行，存活堆包括连接、运行时和其他对象，无法单独归因给缓冲池。GC 周期 22 → 25.5，GC CPU 时间 49.9 → 43.6 ms，调度延迟 P99 桶上界 295 → 262 μs，GC 暂停 P99 桶上界 2.10 → 1.70 ms。桶值来自运行时直方图增量，零样本记为 0。CPUSeconds 是 Go 运行时总 CPU 类别扣除空闲值的估计，不能当作精确进程 CPU 使用量。

另以同一份 review_test.go 连续测试基线、最终版各三次，每次 100 ms。Gzip 链分配次数从 30 降至 28，Timeout 从 32 降至 31。中位耗时分别为 26.70 → 24.04 μs、10.02 → 10.82 μs，Timeout 有回退，顺序执行的短样本仅用于核对分配。

### 复现与长期比较

下面通过恢复单个函数重建本轮基线，无需切换分支。在项目根目录执行，保留两次编译之间相同的工作区。若需跨版本对照，直接把 base 换成独立检出的目标版本。已撤回的候选仅保留测量记录。

```bash
set -eu
export GOMAXPROCS=4 GOWORK=off GOPROXY=off
d=$(mktemp -d)
p="$PWD/internal/tools/testdata/performance/tail"
go test ./internal/tools/testdata/performance/tail -run '^$' -bench BenchmarkLevels -benchtime=100ms -count=3
go build -o "$d/candidate" "$p/main.go"
git show 529ded397:internal/httputil/http_response.go > "$d/old.go"
node --input-type=module - "$d" <<'JS'
import fs from 'node:fs'
const dir = process.argv[2]
const file = fs.realpathSync('internal/httputil/http_response.go')
const fn = /^func CopyHeaders\([\s\S]*?^\}/m
const old = fs.readFileSync(dir + '/old.go', 'utf8').match(fn)[0]
fs.writeFileSync(dir + '/base.go', fs.readFileSync(file, 'utf8').replace(fn, () => old))
fs.writeFileSync(dir + '/overlay.json', JSON.stringify({ Replace: { [file]: dir + '/base.go' } }))
JS
go build -overlay="$d/overlay.json" -o "$d/base" "$p/main.go"
node "$p/compare.mjs" "$d/base" "$d/candidate" -rate 800 -limit 512 -n 10000 > "$d/report.json"
```

[比较工具](../internal/tools/testdata/performance/tail/compare.mjs)拒绝不匹配的环境字段、缺失样本和失败请求。可通过环境变量 `TAIL_BUDGETS` 传入 JSON，例如 `{"P95NS":20000000,"P99NS":50000000,"P999NS":100000000,"RPS":790}`。这些是示例值。超过时延上限或低于成功吞吐下限时，报告保留并返回非零退出码。预算作用于候选各轮中位数。固定机器、Go 版本、速率、并发上限、正文、预热方式和后台负载后再设预算。常规门禁只运行排名、直方图差分、配对与预算测试。

## 并发与内存专项

基线为本地提交 `529ded397`，候选为本轮工作区。机器为 Apple M1 Pro，Go 1.26.0，4 P。按稳定模块清单 26、29、32、35、37、39、44、47、48 检查取消、资源所有权、并发一致性、容量、路由、传输、指标与测量。[原始数据](../docs/evidence/benchmarks/concurrency-529ded397.json)按每组十对保存，不删除慢样本。每对以候选耗时除以基线耗时，配对变化取十个比值的中位数。两列绝对耗时各自取中位数，与配对比值可能方向不同。

### 设计与取舍

- [路由](../router/cache.go)在原有原子索引旁增加 256 个原子计数，每个缓存增加 2 KiB 计数存储。空桶跳过读锁，冲突仍查完整键。冻结缓存满载后，重复动态路径遇到写锁忙时直接使用请求内结果。这可能推迟新热点被缓存，保留全局 FIFO 及容量。4096 个 ID 轮换、各 300 万次操作的独立 mutex 采样中，`cachedMatchParts` 累计等待 1803.63 → 31.21 ms，`storeMatch` 1566.96 → 22.15 ms，两者调用栈重叠，不能相加或直接换算为请求延迟。
- [指标](../metrics/collector.go)以单次原子更新发布 HTTP 总数和错误数，计数窗口满时在锁内合并到饱和的 64 位统计。首次使用、合并、快照及重置共用原锁。普通指标名称仍由锁保护。覆盖零值、并发读写与重置、窗口迁移和饱和边界。
- [超时](../middleware/timeout/timeout.go)只在接收完成结果并正常回放后复用记录器。每个中间件单独使用可被 GC 清理的池，每个记录器最多保留 64 KiB 正文容量。池的总容量没有固定上限。重置时替换响应头映射、丢弃已提交快照并保留原大小限制。取消、超时、异常和超限路径不回收仍有所有权风险的记录器。
- [压缩](../middleware/compression/gzip.go)保持默认压缩级别和四个空闲压缩器。常见的单个 gzip 编码直接识别，复杂编码继续走权重解析。空 Vary 的简单字段直接写入，多值、重复和带逗号的情况继续合并去重。
- 第一版用容量 16 的通道复用正文，并把空闲压缩器从 4 个增至 8 个。128 B 超时写入配对耗时增加 28.1%，96 并发 gzip 的 P99 增加 29.3%。这两项变更已撤回，保留在数据的 `initial` 部分。第一轮与修订版均同时调整了多项因素，不能把端到端变化归于单个改动。

### 回环 HTTP 实测

每轮在同进程中启动真实 HTTP/1.1 服务和共享连接池，固定 32 或 96 个闭环客户端，各预热 4 次后共请求 4096 个 ID。链路包含可选 Gzip、10 秒 Timeout、请求 ID、冻结路由和 HTTP 采集。正文为四位 ID 加 4096 字节重复文本。计时涵盖读完正文、解压与校验，另检查状态、响应头与采集总数。修订版对照共计 327680 次计时请求，均通过校验。

| Gzip | 并发 | P95 ms 基线 → 修订 | 配对变化 | P99 ms 基线 → 修订 | 配对变化 | P99 改善轮数 |
|---|---:|---:|---:|---:|---:|---:|
| 关 | 32 | 4.16 → 3.51 | −7.9% | 7.37 → 4.93 | −14.3% | 6/10 |
| 关 | 96 | 13.67 → 11.08 | −25.0% | 20.34 → 16.61 | −23.2% | 6/10 |
| 开 | 32 | 3.80 → 4.98 | +29.0% | 5.67 → 8.60 | +18.6% | 3/10 |
| 开 | 96 | 18.72 → 10.74 | −47.2% | 78.74 → 14.99 | −56.6% | 9/10 |

96 并发压缩组改善轮数最多，但基线尖峰明显。32 并发压缩组总耗时也增加 20.6%。未压缩的两组各有四轮 P99 未改善。闭环负载会随延迟上升降低发包速率，客户端和服务端共用 CPU，不能据此承诺线上分位数或稳定吞吐。下一次应分离压测端，在固定到达率下同时采集压缩 CPU、GC 暂停、调度延迟和响应压缩比。

### 并行单写入与链路

Pressure 用 16 个并发执行者写入重复文本，分配指每操作分配量，不代表常驻内存。16 KiB Timeout 节约约 16 KiB，Gzip 两档都少分配 5 次，但 16 KiB 压缩耗时增加 16.4%。保留协议协商和响应头的分配优化，压缩 CPU 成本仍需验证。

| 场景 | ns/op 基线 → 修订 | 配对耗时变化 | B/op | 分配次数/op |
|---|---:|---:|---:|---:|
| Pressure/Timeout/128 | 1395 → 1255 | -11.9% | 2128 → 1888 | 19 → 17 |
| Pressure/Gzip/128 | 8970 → 8275.5 | -2.6% | 1674.5 → 1531 | 20 → 15 |
| Pressure/Timeout/16384 | 4990 → 1531 | -70.5% | 18384 → 1892 | 19 → 17 |
| Pressure/Gzip/16384 | 16436.5 → 19532.5 | +16.4% | 2062 → 1945 | 20 → 15 |
| Dispatch/1 | 195.2 → 193 | +1.3% | 368 → 368 | 2 → 2 |
| Dispatch/4096 | 676.5 → 420.8 | -36.1% | 780 → 775 | 3 → 2 |
| Dispatch/mixed | 310.3 → 246.8 | -15.3% | 409 → 410 | 2 → 2 |
| Observe | 88.6 → 59.2 | -33.5% | 0 → 0 | 0 → 0 |
| Chain/JSON | 424 → 415 | -0.3% | 96 → 96 | 4 → 4 |
| Chain/Route | 611.6 → 618.8 | -3.3% | 464 → 464 | 6 → 6 |
| Chain/ID | 1486.5 → 1416.5 | -15.6% | 1313 → 1313 | 15 → 15 |
| Chain/ContextID | 1278.5 → 1218 | -3.7% | 881 → 881 | 11 → 11 |
| Chain/Timeout | 10762 → 11183.5 | +4.5% | 3397 → 3222 | 34 → 32 |
| Chain/Gzip | 27254 → 26167 | -3.5% | 2684 → 2607 | 35 → 30 |

修订版首次 `make performance` 的 Chain/Route、ID、Timeout、Gzip 超限，完整输出保存在 `firstGate`。结束后主机一分钟负载约 138，同一基线的单一路由从 143.9 到 2244 ns/op 均有出现。保持代码和阈值不变，独立复测通过全部阈值。表中 Pressure 为单独执行的十对，其他行使用复测的十对。主机负载波动很大，两次结果均需保留，耗时应在隔离机器上复核。

### 复现

在仓库根目录使用同一份[探针](../internal/tools/testdata/performance/pressure_test.go)分别编译两个版本。压测只访问本机回环。不要与门禁、其他基准或服务压测并行执行。原始数据的 `http` 保存每轮的 P50、P95、P99 和计时窗口，单位纳秒。`benchmarks` 保存每操作耗时、分配字节和分配次数。每轮 HTTP 对照用独立进程。

```bash
set -eu
export GOMAXPROCS=4 GOWORK=off GOPROXY=off
d=$(mktemp -d)
mkdir "$d/base"
git archive 529ded397 | tar -x -C "$d/base"
p="$PWD/internal/tools/testdata/performance"
for side in base candidate; do
  root="$PWD"
  if [ "$side" = base ]; then root="$d/base"; fi
  (cd "$root" && go test -c -o "$d/$side.test" "$p/review_test.go" "$p/pressure_test.go")
done
for group in http pressure; do
  for i in $(seq 1 10); do
    sides='base candidate'
    if [ $((i % 2)) = 0 ]; then sides='candidate base'; fi
    for side in $sides; do
      if [ "$group" = http ]; then
        "$d/$side.test" -test.run='^TestPressureHTTP$' -test.v > "$d/http-$side-$i.log"
      else
        "$d/$side.test" -test.run='^$' -test.bench='^BenchmarkPressure$' -test.benchmem -test.benchtime=250ms > "$d/pressure-$side-$i.log"
      fi
    done
  done
done
for side in base candidate; do
  "$d/$side.test" -test.run='^$' -test.bench='^BenchmarkDispatch$/^4096$' -test.benchtime=3000000x -test.mutexprofile="$d/$side.mutex"
  go tool pprof -top -cum "$d/$side.test" "$d/$side.mutex"
done
make performance BASE_DIR="$d/base" > "$d/performance.json"
```

## 第三轮路由与传输优化

本轮以第二轮结束时的本地工作区为直接对照，另用已提交的 `e46eba61f` 做独立对照。两次 `make performance` 均通过原有阈值。[原始样本](../docs/evidence/benchmarks/transport-e46eba61.json)中的 `third` 和 `vHEAD` 分别记录这两次对照。第二轮工作区没有独立提交，精确复跑应使用保存的源码快照，已提交的对照可按下方步骤复现。样本限于本机 Go 1.26.0、4 P，不代表线上吞吐或尾延迟。

### 回退复核

[缓存索引](../router/cache.go)直接指向带有独立缓存键的不可变匹配结果。原来仅记录匹配方法的内部字段已移除，缓存键按请求方法区分 GET 与 HEAD。缓存碰撞时仍检查完整键。清理只对非空槽执行原子写。[匹配器](../router/matcher.go)迭代跳过无分支的字面量链，逐段校验分隔符。遇到转义或分支时回到通用匹配。开启 405 后，[冻结阶段](../router/router.go)按首段索引字面量子树。首段含参数或通配符的方法保留整棵树，避免漏掉回溯匹配。

路由专项在三份源码间轮换六种顺序，每项 150 ms，各六次。以下为各组中位数，百分比为本轮与第二轮同轮耗时比值的中位数。405 数据包含错误 JSON 的编码成本。

| 场景 | e46eba61f ns/op | 第二轮 ns/op | 本轮 ns/op | 配对变化 | 第二轮 → 本轮分配次数 |
|---|---:|---:|---:|---:|---:|
| 容量 1 交替写入 | 571.6 | 595.4 | 576.2 | +3.0% | 8 → 7 |
| 63 段，每次清缓存 | 2552.5 | 2322 | 1193.5 | −47.7% | 8 → 7 |
| 64 段，每次清缓存 | 2201 | 2406.5 | 1256.5 | −47.1% | 8 → 7 |
| 65 段，每次清缓存 | 2404 | 2452 | 1808.5 | −33.5% | 8 → 7 |
| 405，2 个方法 | 1591 | 1567.5 | 1444 | −8.7% | 14 → 13 |
| 405，16 个方法 | 2763 | 2969 | 2031 | −30.0% | 14 → 13 |
| 405，64 个方法 | 7430 | 7483 | 4217 | −43.4% | 14 → 13 |

交替写入从 910 降至 862 B/op，与已提交版本相同。索引发布本身通过预分配结果的零分配测试。交替写入耗时没有稳定改善。短样本中 64 段缓存命中的配对耗时增加 19.4%，与冷匹配分开评估。

**热缓存复核**。该深层基准设置了容量 1。唯一的条目总是落在同一个槽，因此最终版直接选槽 0，仍比较完整键。重新交错执行六轮 `-test.bench='^BenchmarkRoutePathPoolBoundary$/^segments=6[345]$/^warm=true$' -test.benchtime=300ms`，每次使用独立进程。原始数据中的 `warm` 记录以下对照。上面的三方对照在这项调整前完成。

| 路径深度 | e46eba61f ns/op | 调整前 ns/op | 最终 ns/op | 相对调整前的配对变化 |
|---|---:|---:|---:|---:|
| 63 | 211.2 | 216.4 | 171.2 | −20.1% |
| 64 | 215.1 | 223.3 | 178.2 | −19.7% |
| 65 | 233.0 | 224.1 | 168.8 | −30.7% |

容量大于 1 时继续使用带随机种子的路径哈希，不能将上述收益外推到默认容量。

### 请求上下文和响应

[请求 ID](../middleware/requestid/helpers.go)沿用已验证的上下文，优先级仍为上下文、请求头、生成器。请求头使用标准库规范拼写，写回仍克隆原请求头。[JSON 编码](../contract/response.go)将成功和错误响应对象放入已有的有界缓冲池，归还前清空业务对象、错误详情及请求 ID 引用。编码成功后才提交响应头，保留失败降级与短写检查。请求与路由上下文仍由读取方持有，未放入池中。

| 250 ms × 10 对 | 第二轮 → 本轮 ns/op | 配对变化 | B/op | allocs/op |
|---|---:|---:|---:|---:|
| JSON | 446 → 394.5 | −14.9% | 144 → 96 | 5 → 4 |
| 路由与 JSON | 583.1 → 546.2 | −9.9% | 512 → 464 | 7 → 6 |
| 默认请求 ID 链 | 1423.5 → 1255.5 | −13.0% | 1473 → 1313 | 21 → 15 |
| 禁用请求头写回 | 1181.5 → 1066.5 | −12.1% | 1025 → 881 | 16 → 11 |
| 超时链 | 10222 → 10386 | −0.9% | 3558 → 3398.5 | 40 → 34 |
| gzip 链 | 25024.5 → 24827.5 | +2.5% | 2829.5 → 2667.5 | 41 → 35 |

超时和压缩链均少了六次分配。对已提交版本，超时链配对耗时增加 6.8%，gzip 降低 2.2%。两者与上轮对照的方向不同，暂无证据表明其延迟稳定下降。固定 ID 路由相对第二轮变化 +1.6%，相对已提交版本变化 −25.3%。

### 最终版本复测

加入单槽优化后，重新对照 `e46eba61f` 跑十对 `make performance`。以下为原始数据 `final` 的配对耗时变化，包含自上次提交以来的全部改动。固定 ID −24.5%，混合访问 −7.6%，4096 ID −1.7%，JSON −17.0%，路由与 JSON −8.0%，默认请求 ID 链 −16.7%，仅上下文 ID 链 −12.4%，超时 −1.0%，gzip +1.6%。固定 ID 仍为 368 B/op、2 次分配。长查询串存活堆增量中位数 45,992 B。全部阈值通过。各轮机器负载不同，应在同一对照内解读变化。

### 验证范围

按稳定模块清单 27、29、32、35、37–39、47、48 核对上下文、容量、路由匹配、响应与中间件行为。16,000 次请求对照沿用第二轮样本。补充的测试覆盖混合首段、隐式 HEAD、取消传播、请求头隔离及缓冲区清理。复现路由专项时沿用第二轮编译步骤，将计时改为 150 ms，筛选 `^Benchmark(OptParamRoute|FrozenAllowLookup|RoutePathPoolBoundary|Traversal)$`，采样顺序见 JSON 的 `router.order`。

## 第二轮路由优化（历史记录）

本轮基线为 `e46eba61f`。保留原性能阈值、标准库接口和全局 FIFO 容量。按稳定模块清单第 27、29、32、35、37、47、48 项核对上下文、所有权、同步、容量、匹配优先级、并发测试与测量。

- [匹配器](../router/matcher.go)逐段读取原始路径，先分段再解码。只在分支成功后回填参数，前八个临时值放在栈上。命中更多参数时按最终路由的参数数量申请一次临时存储。移除了路径和参数切片池。405 检查不捕获参数，但多个候选方法可能重复解析路径。
- [缓存](../router/cache.go)用 64 个原子指针索引已有条目。每次命中比较完整键，冲突回退到原表。写入、替换、淘汰、清理仍由同一把锁串行处理。64 位平台每个缓存增加 512 B 指针槽，发布条目另分配一个索引对象。动态路径的首次准入和持续写入需要额外关注。
- [回归测试](../router/traversal_test.go)在基线和候选版本均通过。另用空段、a、b、fixed、%2f、a%2fb、%25、%20、x、%C3%A9 组成三段路径，组合冻结和转义开关，依次发 GET、HEAD、POST、GET。两版 16,000 次状态码、Allow 和响应体逐条相同。该对照是本地抽样，未覆盖所有业务路由。

### 配对结果

[十对原始数据](../docs/evidence/benchmarks/performance-e46eba61.json)来自同机 4 P、每项 250 ms 的 `make performance`。表中两列耗时各自取中位数，配对变化先算每一对的比值再取中位数。第一版只改匹配器时固定 ID 的配对耗时增加 15.0%，未通过门禁。该次基线跨度为 160.9 到 318.1 ns/op，不能据此断定回退由匹配器导致。增加缓存索引后重新与同一提交对照，所有阈值通过，长查询串样本的存活堆增量中位数为 48,552 B。

| 场景 | 基线 ns/op | 候选 ns/op | 配对变化 | 候选分配次数 |
|---|---:|---:|---:|---:|
| 固定 ID | 143.1 | 106.6 | −25.2% | 2 |
| 混合流量 | 243.7 | 199.4 | −12.9% | 2 |
| 4096 个 ID | 445.6 | 459.2 | −7.2% | 3 |

4096 个 ID 的短样本中两种统计口径方向相反。等门禁退出后，单独运行六对 1 s 样本，基线与候选中位数为 508.3 和 474.1 ns/op，配对变化 −4.0%，其中两对变慢。分配中位数从 786 增至 789.5 B/op。该场景收益不稳定，不能据此推断线上吞吐或尾延迟改善。

### 复现与边界

用 `git archive e46eba61f` 解包到独立的基线目录，将候选的 `router/traversal_test.go` 复制进基线的 `router/`。运行 `make performance BASE_DIR="$base"`。长样本使用同一份 `internal/tools/testdata/performance/review_test.go` 在两棵源码树内分别编译，选择 `-test.bench='^BenchmarkDispatch$/^4096$' -test.benchtime=1s`。路由专项使用以下命令，两边均先编译，随后交错运行五对，每轮交换先后顺序。所有实验首轮先跑基线。

```bash
GOMAXPROCS=4 go test -c -o "$out" ./router
GOMAXPROCS=4 "$out" -test.run='^$' -test.benchmem -test.benchtime=120ms \
  -test.bench='^Benchmark(Traversal|FrozenAllowLookup|RoutePathPoolBoundary|OptStaticRoute|OptParamRoute|OptParallelStatic|OptCacheKey)$'
```

[专项数据](../docs/evidence/benchmarks/performance-e46eba61.json)的 `router120ms` 包含全部五对。下表前四行只测未缓存的路由树遍历，长后缀为 1024 个 `/part`。完整 HTTP 处理仍需解析 URL、散列缓存键、生成响应，不能把局部收益外推到请求总耗时。

| 场景 | 基线 → 候选 ns/op | 基线 → 候选 B/op | 基线 → 候选 allocs/op |
|---|---:|---:|---:|
| 单参数 | 137.6 → 106.8 | 416 → 416 | 1 → 1 |
| 静态分支回退 | 188.9 → 166.2 | 416 → 416 | 1 → 1 |
| 长后缀首段未命中 | 9941 → 36.13 | 59692 → 0 | 10 → 0 |
| 长后缀通配符 | 9782 → 111.6 | 60108 → 416 | 11 → 1 |
| 容量 1 交替写入 | 511.5 → 510.8 | 862 → 910 | 7 → 8 |
| 405 查找，64 种方法 | 6022 → 6737 | 3044 → 3043 | 14 → 14 |
| 65 段完整路径，每次清缓存 | 1868 → 2228 | 4638 → 2613 | 12 → 8 |

主要取舍是高频命中减少读锁竞争，代价为每次写入增加一个 48 B 索引对象。63 至 65 段完整路径反复清缓存时配对耗时增加约 13% 至 19%，包含索引清空成本。405 的 16 和 64 方法组分别增加约 8% 和 12%。后续应将多方法共享前缀和深层冷匹配拆开采样，再判断是否对这些场景复用分段结果。原性能门禁未包含这些专项组。

## 第一轮实施结果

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

基线的[缓存写入](../router/cache.go#L114)已复制 key.path，但 key.method、[匹配结果中的方法](../router/dispatch.go#L258)和[路径参数](../router/matcher.go#L37)仍可引用原请求行的底层字符串。原路径分段（`git show e46eba61f:router/pool.go`）和[参数存储](../contract/context_core.go#L45)保留字符串切片。Go 1.26 的 net/http 在 parseRequestLine 中用 strings.Cut 拆分请求行。短路径满足 1024 字节准入限制，查询串虽未进入匹配逻辑，却能随底层字符串一起存活。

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

- 轮换组在 4 P 下为固定组的约 4.8 倍。独立采样显示 [storeMatch](../router/cache.go#L82) 的调用栈占 mutex 累计等待的 97.06%，[newMatchResult](../router/matcher.go#L37) 占分配字节采样的 50.94%。即使拒绝首次准入，仍先取排他锁。优先比较单次访问流量绕过写入和现有策略，随后再评估分片。分片可能改变全局 FIFO 与容量分布。测试需包含热点夹杂扫描流量。
- 固定组的分配采样主要为 Request.WithContext 和 context.WithValue，分别占 87.39% 和 12.51%。[请求上下文发布](../router/dispatch.go#L318)支撑外层观察和参数隔离。不要原地修改调用方的 Request。现有 core 静态请求中位数 175.3 ns/op，参数请求 146.3 ns/op，均为 368 B、2 次分配。单凭这些值没有理由重写 [handlerFast](../core/http_handler.go)。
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
go test -p 1 -run '^$' -bench '^(BenchmarkAppServeHTTP.*|BenchmarkOpt(StaticRoute|SingleParam|ParamRoute|ParallelParam|ParallelStatic)|BenchmarkRouteCachePathLength|BenchmarkWrite(Response|Error|ResponseStruct)|BenchmarkBaseCollectorObserveHTTP|BenchmarkTimeoutOverheadShort|BenchmarkRequestIDMiddleware|BenchmarkMemoryCacheGet(SetParallel)?|BenchmarkCompressionEnabled)$' -benchmem -benchtime=300ms -count=5 ./router ./core ./contract ./metrics ./middleware/timeout ./middleware/requestid ./store/cache ./middleware/compression
```
