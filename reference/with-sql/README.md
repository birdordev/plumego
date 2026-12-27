# SQL 写入与事务发件箱

这个独立模块使用 SQLite 和 `database/sql` 演示同一服务的迁移、CRUD、幂等写入、并发更新和事件投递。SQLite 驱动依赖位于本模块。

## 运行

```sh
cd reference/with-sql
go run . -migrate -db items.db
read -rs SQL_API_TOKEN
export SQL_API_TOKEN
go run . -db items.db
```

默认监听 `127.0.0.1:8090`。使用 `GET /healthz` 检查进程，使用 `GET /readyz` 检查数据库。资源接口要求 `Authorization: Bearer <SQL_API_TOKEN>`。可以使用下列请求创建记录。

```sh
curl -fsS -i http://127.0.0.1:8090/items \
  -H "Authorization: Bearer $SQL_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-create-1' \
  -d '{"name":"widget"}'
```

- `POST /items` 返回 201、`Location` 和 `ETag`。24 小时内，同键同内容重放原始 201。同键异内容返回 409。
- `GET /items/:id` 返回当前记录和版本标签。
- `PUT /items/:id` 和 `DELETE /items/:id` 要求一个强 `If-Match` 标签或 `*`。标签过期或记录已消失时返回 412。更新和版本判定在同一 SQL 语句中完成。
- 创建时将资源、重放收据和待发送事件一起提交。worker 每轮处理最多 16 条事件，并为整轮设置 5 秒时限。投递失败后，下轮沿用同一个事件 ID 重试。
- 本地消费者以事件 ID 为主键，将投递结果写入 `delivered_events`。进程在写入后、删除发件箱记录前退出时，重启会补做确认，并保留原来的投递结果。接入其他消费者时，也需要为它实现持久去重。

## 分进程运行

默认同一进程运行 HTTP API 和 worker。也可在两个终端使用同一个数据库文件运行两个进程。

```sh
go run . -migrate -db items.db
go run . -mode api -db items.db
# 在另一个终端运行，worker 无需 SQL_API_TOKEN
go run . -mode worker -db items.db
```

更新已有示例数据库时，先停止进程并重新执行迁移。迁移会保留旧版资源和待投递事件。两个进程分别持有最多一个数据库连接。此示例按一个 API 进程和一个 worker 进程运行。

## 组合回归

执行 `go test -race -count=1 ./...` 检查独立 SQLite 连接并发占用幂等键、事务回退和文件重开。测试使用问号占位符，不代表已验证 MySQL 或 PostgreSQL。订单验收用临时数据库触发器把取消审计与发件箱写入同一事务，覆盖提交失败、提交后重开和消费后确认丢失。该触发器只存在于测试中。

## 订单交接练习

在本目录设置独立的 `ORDER_API_TOKEN`，执行 `go run ./cmd/orders`。服务只监听 127.0.0.1:8097。使用 Bearer 请求头认证模拟用户 alice，进程重启后重置内存 SQLite 数据。每次请求重新查询组织成员关系。订单服务限制请求处理时间为五秒，按路由模板、状态码和响应大小记录访问，不记录原始路径或凭据。超时后仍须检查写操作的实际结果。示例使用单个数据库连接串行化写事务。

| 请求 | 预期结果 |
| --- | --- |
| GET /orgs/red/orders/1 | 初始 open，取消后 cancelled |
| GET /orgs/blue/orders/1 | 404，隔离其他组织 |
| GET /orgs/red/admin/orders/1 | 只读 HTML |
| POST /orgs/red/orders/1/cancel | 重试返回同一状态，只写一条审计 |
| POST /orgs/red/orders/2/cancel | 409，已完成订单拒绝取消 |

先读 `internal/orders/orders.go` 和查询测试，再接入 `cancel.go` 和取消测试。
运行 `go test -race ./internal/orders` 验证迁移重跑、撤权、角色限制、审计写入回滚和并发请求。
仓库根目录的 `node internal/tools/application-smoke.mjs` 在临时生成应用中按上述顺序加入包和独立 HTTP 测试，每一步执行验证并提交到临时 Git 仓库。实际服务装配见 `cmd/orders/main.go`。

### 持久订单任务

在本目录设置 ORDER_API_TOKEN，使用专用的空数据库文件启动服务。未指定路径时仍使用内存数据库。

```sh
export ORDER_DB_PATH="$(mktemp -d)/orders.db"
go run ./cmd/orders
```

另开终端，使用相同的 ORDER_API_TOKEN 提交订单并查询回执。

```sh
url=http://127.0.0.1:8097/orgs/red/orders/3/job
curl -fsS -X POST -H "Authorization: Bearer $ORDER_API_TOKEN" "$url"
curl -fsS -H "Authorization: Bearer $ORDER_API_TOKEN" "$url"
```

operator 提交新订单或已有的 open 订单。订单和任务在同一事务内落库，组织和订单号共同去重。viewer 只能查询。初始 queued，Worker 每 250 毫秒轮询，成功后为 done，回执为 accepted-3。可稍后再次查询，重启时沿用同一文件。取消订单会同步取消尚未完成的任务，保留已完成回执。

每次领取租约 30 秒，进程退出后下一实例可在到期时接管，第三次到期进入 dead。每次领取递增 `attempt` 作为占用代次。完成时由 SQLite 在同一次写入中核对组织、订单、运行状态、代次和当前时间。到期、取消或被接管后更新零行，Worker 放弃旧结果并继续轮询。重复提交不会重置死信。保留任务行和代次，避免删除重建后旧执行者重新匹配。测试通过可控时间和重开文件模拟中断，并实际启动 Worker 验证处理与退出。本例只写本地回执，外部副作用需另行去重。多节点调度和故障演练见 [with-scheduler](../with-scheduler/README.md)。

### 取消订单的投递和恢复

取消接口在同一事务内变更订单、写入审计和 cancellation_outbox。每个组织的同一订单只能取消一次。重复请求不会补发事件。升级时不会为已取消的历史订单补写事件。

现有 Worker 每轮先处理一条待投递的取消事件，再处理原有任务。领取时增加 attempts，消费方用组织和订单号作为联合主键写入 cancellation_receipts，最后单独确认 delivered。进程在确认前中断时，下次启动允许重复投递。示例只保证本地回执唯一。外部消费方也需要持久化相同的去重标识。队列只由受信任的后台进程读取，HTTP 没有直接重放入口。

同一事件允许两个进程同时领取。文件模式的 SQLite 写锁等待上限为 1 秒。投递次数 `attempts` 包含中断与重复领取，和下述失败次数分开计数。

- 回执写入或确认遇到 SQLite 约束错误、写入未生效时，按组织与订单记录失败阶段 `receipt` 或 `ack`、失败次数和下次重试时间。新领取会跳过退避中的事件，1 秒后允许重试。累计 3 次失败后停止自动领取，重启后继续隔离。已在途的投递仍可成功。
- 只有回执存在时才能确认。确认和清除失败记录一起提交。失败记录不包含异常正文。缺表、连接错误、上下文取消或无法保存失败记录时，Worker 返回错误，交由调用方处理。
- 升级前停止旧 Worker 并备份数据库。启动时 `Migrate` 增建 `cancellation_failures` 表与清理触发器，保留原有回执。旧版不会跳过隔离事件，禁止混跑。回退前停机，对账并处理未确认事件，保留备份和失败记录。

人工恢复时先暂停领取，检查失败阶段、订单、审计及已有回执，修复原因。仅对核实仍待投递的单条事件绑定组织和订单号执行以下语句。确认影响一行后恢复 Worker。不要删除回执或重置尝试次数。

```sql
DELETE FROM cancellation_failures
WHERE org=? AND id=? AND failures>=3
  AND EXISTS (SELECT 1 FROM cancellation_outbox q
              WHERE q.org=cancellation_failures.org
                AND q.id=cancellation_failures.id AND q.delivered=0);
```

[双进程测试](internal/orders/outbox_process_test.go)在第二个进程领到同一事件后强制终止首个进程，重开文件检查两个组织的回执。[故障隔离测试](internal/orders/outbox_failure_test.go)用虚拟时钟检查后续事件进度、退避、重启和失败传播。

[进程中断测试](internal/orders/outbox_test.go)通过 HTTP 处理器写入，在提交前、提交后、回执落盘后确认前分别退出进程，重开文件验证状态、尝试次数和租户边界。[原有触发器测试](order_recovery_test.go)单独覆盖通用 Outbox。
