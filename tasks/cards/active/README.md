# Active Task Cards

`tasks/cards/active/` is the live execution queue for near-term Plumego work.

Rules:

- keep only actionable cards here
- move completed cards to `tasks/cards/done/`
- prefer one primary module
- keep each card small enough for one focused implementation pass
- keep each card within the context budget limits: five files, three validation commands, and one reversible commit
- make the next card obvious without rereading the whole roadmap

State model:

- `active` means the card is executable now
- `blocked` means the card still matters but cannot be executed yet
- `done` means the work is complete and validated
- `superseded` means the card is no longer the right execution unit

Current implementation:

- `active/`, `blocked/`, and `done/` exist as physical directories today
- if a card is blocked, move it to `tasks/cards/blocked/`
- if a card is superseded, replace it with a clearer active card and retire the stale unit intentionally
- remove stale items from the front of the queue quickly so the live queue stays trustworthy

Maintenance rules:

- the front of `active/` should represent the real next work, not an outdated snapshot
- completed cards should be archived promptly with the actual validations that ran
- new cards should be added only after they are small, bounded, and aligned with the current roadmap
- if a card expands beyond one focused pass, replace it with smaller cards rather than stretching its scope

Read order:

1. `AGENTS.md`
2. the matching `specs/task-routing.yaml` entry
3. the active card itself
4. the card's `Recipe:` file, if present
5. the target module manifest, when module behavior changes

The active queue is an execution surface, not an archive.

## Active Queue

下一步按[框架完整度与可扩展性计划 F9–F12](../../framework-completeness-f9-f12.md)执行。先完成 2161，其余三项可独立验收。2162 和 2163 分别更新同一篇发现文档，建议顺序合并。

1. P0 · [2161 — 阻止已到期的 KV 占用和完成写入](2161-kv-expiry-at-write.md)
2. P1 · [2162 — 让 Consul 慢订阅者取得最新快照](2162-consul-latest-snapshot.md)
3. P1 · [2163 — 让 etcd 发现的 IPv6 实例可被 HTTP 客户端解析](2163-discovery-ipv6-url.md)
4. P1 · [2164 — 空文本增量不应完成订单摘要](2164-summary-empty-delta.md)

2148–2160 已归档，见 [F5–F8 验收记录](../../framework-completeness-next.md#4-验收记录)。
