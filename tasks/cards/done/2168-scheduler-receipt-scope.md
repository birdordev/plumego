# Card 2168 — 核对调度回执归属

Milestone: 框架完整度 F10
Recipe: specs/change-recipes/fix-bug.yaml
Context Package: implementation
Priority: P0
State: done
Primary Module: reference/with-scheduler
Owned Files: reference/with-scheduler/transitions.go, reference/with-scheduler/queue_postgres_test.go
Depends On: 2167

Goal: 只有目标租户的同一运行回执可以恢复丢失的确认。

Scope: 按版本解析完成键并联查运行记录。测试提交时间与领取时间使用同一时钟。

Non-goals: 不更改数据库表或自动回填。与 2167 一起部署或回退。

Files: [transitions.go](../../../reference/with-scheduler/transitions.go)、[queue_postgres_test.go](../../../reference/with-scheduler/queue_postgres_test.go)。

Tests: TestResultDeduperRejectsInvalidScope、TestPostgresWorkerRecoversMissingAckAfterAttemptLimit。数据库测试使用隔离的 PLUMEGO_TEST_POSTGRES_DSN，跳过不能计入通过。

Docs Sync: [去重和迁移说明](../../../x/messaging/mq/README.md#duplicate-protection-optional)。

Done Definition: 核对正常和失败终态，复核质量清单第 6、22、26、28、31、41、47、52 项。

Outcome: 4192d0702，本机 PostgreSQL 17 临时库连续三轮通过。首次测试在进入 Worker 前未领到任务，测试改为显式指定可领取时间。

## 验证

```sh
go -C reference/with-scheduler test -race -timeout 90s -count=3 -run '^(TestResultDeduperRejectsInvalidScope|TestPostgresWorkerRecoversMissingAckAfterAttemptLimit)$' .
```
