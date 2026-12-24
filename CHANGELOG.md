# Changelog

All notable changes to Plumego are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html) for the
stable roots (`core`, `router`, `contract`, `middleware`, `security`,
`store`, `health`, `log`, `metrics`).

Extension families under `x/` carry their own maturity labels and are **not**
covered by the semver guarantee until they reach GA — see
[`docs/concepts/extension-maturity.md`](docs/concepts/extension-maturity.md).

Detailed, evidence-backed release documents live in
[`docs/release/`](docs/release/); this file is the human-readable index.

## [Unreleased]

- Separate framework release notes from CLI binary publication. Add a local file-proxy installation rehearsal and a framework consumer check.
- Generate revision-specific coding agent guides and a stable API symbol index. Report paired benchmark outcomes, autonomous repairs and tokens per successful delivery.
- Reject ambiguous or non-concrete JSON request media types before decoding.

- CLI 增加独立 Go 模块只读诊断、团队导入规则及修复位置。统一命令帮助入口，修正仓库内二进制向独立项目写入本地替换的问题。
- 订单示例增加 SQLite 持久任务、租约接管与回执。离线 AI 示例支持按租户统计和限制摘要请求。
- 发布构建记录版本、提交、框架依赖和校验和。根版本标签按完整版本精确提取本节之后的对应发布记录。

### Added

- CI hardening: Dependabot for GitHub Actions, `cmd/plumego`, reference
  modules, and the website; CodeQL analysis (weekly + on push/PR);
  cross-platform gates (full tests on macOS, build+vet on Windows).
- `golangci-lint` as a zero-finding gate (`make lint`, CI-enforced) covering
  errcheck, govet, ineffassign, staticcheck, and unused.
- Codecov coverage upload and badge; coverage gate on stable roots raised
  from 70% to 90% (current: 96%).
- Automated GitHub Releases on version tags: changelog-extracted notes plus
  cross-compiled `plumego` CLI binaries for linux/darwin/windows.
- `internal/testutil/wait` polling helpers for tests that observe
  asynchronous state; new tests must not synchronize with `time.Sleep`.

### Fixed

- `x/messaging/pubsub`: `SubOptions.Filter` is now tagged `json:"-"` so
  subscriptions with a filter predicate no longer fail persistence
  serialization (the filter is runtime-only and is dropped from snapshots).
- `log`: glog header buffer pool now stores `*[]byte`, removing a per-line
  boxing allocation (`SA6002`).
- `x/ai/filter`: removed dead secret-text computation in the secret filter
  (matches report redacted placeholders only, as documented).
- Migrated remaining in-repo callers off the deprecated `store/kv` `Options`
  alias; the alias itself stays in the frozen v1 API.

## [1.1.0] - 2026-05-18

Full release notes: [`docs/release/v1.1.0.md`](docs/release/v1.1.0.md).

### Added

- Agent workflow improvements: expanded task routing, diff-validation,
  task-bundle, recipe, and manifest guidance so coding agents find landing
  zones and validation paths more deterministically.
- First `v1.0.0` release-ref evidence points and baseline API snapshots for
  selected experimental extension candidates (`x/tenant`, `x/ai/provider`,
  `x/ai/session`, `x/ai/streaming`, `x/ai/tool`, `x/data:file`,
  `x/data:idempotency`, `x/gateway/discovery:core-static`,
  `x/messaging:app-facing-service`).

### Changed

- Website and bilingual documentation synchronized and rebuilt under the
  website gate (release posture, status, architecture, migration, benchmark
  pages).
- Task-queue lifecycle rules tightened so active work remains executable and
  archived cards retain validation outcomes.
- GitHub Actions runtime and CLI install guidance aligned with the
  source-checkout validation model for the nested `cmd/plumego` module.

### Stable API

Zero exported-symbol additions, removals, or signature changes across all
nine stable roots versus `v1.0.0` (snapshot comparison evidence in the
release notes). Upgrading from `v1.0.0` requires no code changes.

## [1.0.0] - 2026-05-15

First stable release. Release decision record:
[`docs/release/v1.0.0.md`](docs/release/v1.0.0.md); full notes:
[`docs/release/V1-RELEASE-NOTES.md`](docs/release/V1-RELEASE-NOTES.md).

### Added

- Nine stable roots with a frozen public API and snapshot-tested surface:
  `core`, `router`, `contract`, `middleware`, `security`, `store`, `health`,
  `log`, `metrics` — all standard-library only.
- Fourteen extension families under `x/` with explicit beta/experimental
  maturity labels and per-module evidence tracking.
- Sixteen reference applications under `reference/` demonstrating the
  canonical wiring patterns, each a standalone module.
- The `plumego` CLI (`cmd/plumego`) for scaffolding and agent helpers.
- Machine-readable control plane under `specs/` with nine boundary checkers
  (`internal/checks/`) enforced in CI.

## [1.0.0-rc.1] - 2026-05-15

Release candidate for `v1.0.0`; observation window passed with no blocking
issues. Notes: [`docs/release/v1.0.0-rc.1.md`](docs/release/v1.0.0-rc.1.md).

## [0.2.0] - 2026-05-12

Pre-1.0 development snapshot. Not covered by the stability guarantee.

[Unreleased]: https://github.com/birdordev/plumego/compare/v1.1.0...HEAD
[1.1.0]: https://github.com/birdordev/plumego/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/birdordev/plumego/compare/v1.0.0-rc.1...v1.0.0
[1.0.0-rc.1]: https://github.com/birdordev/plumego/compare/v0.2.0...v1.0.0-rc.1
[0.2.0]: https://github.com/birdordev/plumego/releases/tag/v0.2.0
