# 发布候选检查清单

当前结论见[发布评估](READINESS.md)。历史版本仍可查阅，根模块与 CLI 需要分别验收。

## Release Candidate Inputs

- Target ref: a concrete git commit.
- 根标签使用 `vX.Y.Z`，CLI 标签使用 `cmd/plumego/vX.Y.Z`。预发布可追加 `-rc.N`。
- Release notes: implemented behavior only.
- Stable root API snapshots: files under `docs/baselines/stable-api/snapshots/`.
- Extension evidence snapshots: files under `docs/baselines/extension/snapshots/`.
- Gate output: recorded command list and pass/fail result.

## Required Commands

Run from the repository root:

```bash
make fmt-check
make gates
make lint
go test -timeout 20s ./...
go -C cmd/plumego test -timeout 60s ./...
make website-gates
git diff --check
```

The release candidate is blocked if any command fails or if `gofmt -l .`
prints files. It is also blocked if `pnpm sync` changes files that are not
committed before tagging.

## CLI Install Evidence

Verify the pinned framework module first. The historical v1.1.0 tag
declares github.com/spcent/plumego. Check the module directive before
choosing a version for github.com/birdordev/plumego. Update the CLI
requirement, checksums and scaffold ReleaseVersion together.

From the root, run the source smoke before tagging. After pushing the
nested module tag cmd/plumego/vX.Y.Z, verify its suffix and latest on
Linux and macOS. Record the resolved versions, checksums and logs.
根标签核对 CHANGELOG，在空模块缓存的外部项目中获取并构建指定框架版本，只发布框架说明。CLI 子模块标签在两个平台均通过安装验收后单独发布六个二进制、manifest.json 和 checksums.txt。候选版标记为预发布，不更新仓库默认发布。仅正式版本检查 latest，预期版本应与标签后缀一致。

本地演练使用全新的输出目录，以下版本号仅作示例。发布前确认工作区干净，记录 Git 提交，并针对宿主系统选择对应文件。

```bash
CLI_VERSION=v0.1.0-rc.4
OUT=$(mktemp -d)/dist
node internal/tools/cli-release.mjs "$CLI_VERSION" "$OUT"
(cd "$OUT" && sha256sum -c checksums.txt)
node internal/tools/application-smoke.mjs --binary "$OUT/plumego-$(go env GOHOSTOS)-$(go env GOHOSTARCH)" "$CLI_VERSION"
```

构建工具核对 CLI 依赖与模板固定版本，输出清单包含源码修订、提交日期、框架版本、工具链及工作树状态。正式工作流拒绝脏工作树和标签或提交不匹配的构建。根标签另用 `node internal/tools/release-plan.mjs "$VERSION"` 校验变更日志，要求唯一非空版本章节。仓库内演练使用 `cmd/plumego/dist` 下的全新子目录，避免在根目录创建 dist。

在已有 CLI、模板和 SQL 依赖下载缓存的机器上，提交 CLI 源码后运行下列离线验收。脚本从 HEAD 打包独立 CLI 模块，按指定版本和 latest 各执行一次空模块缓存安装与全部模板验收。文件代理只列出一个 CLI 版本，因而不能证明公开版本排序。子进程禁用公共校验服务和直接 VCS 下载，保留本机编译缓存。缺失依赖时先按正常流程运行源码验收。

```sh
node internal/tools/local-install.mjs v0.1.0-rc.4
```

在 Linux 或 macOS 验收源码及公开版本，预发布跳过 latest

```bash
node internal/tools/application-smoke.mjs
node internal/tools/application-smoke.mjs "$CLI_VERSION"
case "$CLI_VERSION" in *-*) ;; *) node internal/tools/application-smoke.mjs latest "$CLI_VERSION" ;; esac
```

If this fails, the release may still document source installation from a checked
out repository, but it must list tagged CLI install as a known blocker.

## CLI Stable Smoke

The `cmd/plumego` test suite must include and pass smoke coverage for:

- `plumego new` generating a canonical project from a source checkout.
- `go mod tidy` in that generated project.
- `plumego build`, `plumego test`, and `plumego check` against the generated project.
- JSON and YAML `version` command-result output.
- Text command help output.

## Evidence Rules

- Do not use `HEAD` as a substitute for release-history evidence.
- Do not clear `release_history_missing` until two concrete release refs are
  recorded for the candidate module.
- Do not clear `api_snapshot_missing` until snapshots are tied to those release
  refs.
- Do not clear `owner_signoff_missing` without module owner approval recorded
  in the evidence document.
- Do not change an extension `module.yaml` status to `beta` or `ga` in the same
  change that first creates incomplete evidence.

## Release Notes Shape

Use this minimal structure:

```markdown
# Plumego <tag>

## Status

- Module path and version <module@version>
- Stable root compatibility <API check results>
- Extension status <changes by manifest>

## Included

- Implemented behavior and fixes only.

## Evidence

- Commit: <sha>
- Gates: <commands and result>
- Stable API snapshots: <paths>
- Extension snapshots: <paths>

## Known Blockers

- List unresolved release, beta, or compatibility blockers.
```
