# Plumego CLI

A code agent-friendly command-line tool for plumego projects. Designed for automation, CI/CD integration, and AI-assisted development workflows.

## Current Status

- Included in the Plumego planned v1 hardening scope
- Supported as a command-line tool, not as a Go library import surface
- Command behavior and generated output are part of the v1 hardening scope and must stay aligned with the repository's canonical docs

## Features

- **Machine-First Design**: JSON/YAML/Text output formats (default: text)
- **Non-Interactive**: All operations via flags, no prompts
- **Predictable**: Clear exit codes (0=success, 1=error, 2=warning)
- **Composable**: Works seamlessly with jq, grep, pipes
- **Automation-Ready**: Perfect for CI/CD and code agents

Global flags are parsed before the command token. Prefer
`plumego --format json <command>` over placing global flags after the command.
Command help follows the selected output format: JSON/YAML help uses the stable
command-result envelope with the help text under `data.help`, while text help
prints the human-readable usage directly.

## Output Contract

Machine formats are line-oriented and use two explicit shapes:

- Command results use the command-result envelope:
  `status`, `message`, optional `exit_code`, and optional `data`. This applies
  to success, warning, error, help, and any direct `Print(string)` call in JSON
  or YAML mode. A raw string is encoded as `data.value`; it is never emitted as a
  bare JSON string or bare YAML scalar.
- Streaming output uses event objects with `event`, optional `level`,
  `message`, `time`, and `data`. `plumego dev` emits these events in JSON/YAML
  modes after startup because it can produce multiple build, runner, watcher,
  and log updates over time. Event objects are not wrapped in command-result
  envelopes.

Text mode is human-oriented. Command results print a status line plus an
optional JSON data block, while streaming events print the event message with a
level prefix for warnings, errors, and debug output.

## Installation

### Supported Source Install

```bash
# Clone the repository
git clone https://github.com/birdordev/plumego.git
cd plumego/cmd/plumego

# Build and install
go build -o plumego .
sudo mv plumego /usr/local/bin/

# Or just build locally
go build -o ../../bin/plumego .
```

Keep local development binaries under the repository-level `bin/` directory
(`go build -o ../../bin/plumego .`). The source-directory fallback
`cmd/plumego/plumego` is ignored only as a cleanup guard; do not use it as the
normal build target, because it is easy to run a stale binary from the module
directory.

The CLI module pins its framework dependency. See [local development](MODULE.md)
for an isolated workspace and [consumer verification](../../docs/release/PRE_V1_RELEASE_CHECKLIST.md)
for the release gate.

### Tagged Install Verification

Before release notes can advertise `go install
github.com/birdordev/plumego/cmd/plumego@<tag>`, maintainers must run the tagged
install smoke test from `docs/release/PRE_V1_RELEASE_CHECKLIST.md` against the
actual release tag and record the result.

### Verify Installation

```bash
plumego --help
```

## Quick Start

### Create a New Project

```bash
# Create a minimal project
plumego new myapp

# Create the canonical reference-style layout
plumego new myapp --template canonical

# Create an API server
plumego new myapi --template api

# Create a scenario-profile scaffold
plumego new rest-api --template rest-api
plumego new tenant-api --template tenant-api
plumego new edge-api --template gateway
plumego new realtime-api --template realtime
plumego new ai-api --template ai-service
plumego new ops-api --template ops-service

# Create with custom module path
plumego new myapp --template fullstack --module github.com/myorg/myapp
```

Supported templates are: `canonical`, `minimal`, `api`, `fullstack`,
`microservice`, `rest-api`, `tenant-api`, `gateway`, `realtime`, `ai-service`,
and `ops-service`.

The `canonical` template is aligned with `reference/standard-service`: stable
root imports only, explicit config loading, explicit route registration in
`internal/app/routes.go`, `main.run -> app.Start(ctx)` lifecycle ownership,
local handler DTOs, `internal/domain/<name>` business examples, and no `x/*`
capability wiring by default.

The `minimal`, `fullstack`, and `microservice` template names are stable CLI
inputs, but their v1 hardening output now uses the same canonical bootstrap
rather than legacy `internal/httpapp`, frontend, or container scaffolds.

When `plumego new` runs from a Plumego source checkout, generated `go.mod` files
include a local `replace github.com/birdordev/plumego => <checkout>` directive so
pre-release source workflows can build against the checked-out framework.
Outside a checkout, new applications use the CLI's tested framework revision.
Use `--plumego-dir /path/to/plumego` for local development or
`--plumego-version <version>` to pin a different compatible version.

可执行文件位于源码目录时，在仓库外运行仍使用固定依赖。判断本地开发模式只看当前工作目录及显式依赖参数。

### 统一帮助入口

`plumego help agents diagnose` 与 `plumego agents diagnose --help` 返回相同帮助。命令后的 `-h`、`--help` 在执行前处理，遇到独立的 `--` 后停止识别。机器输出用 `plumego --format json agents diagnose --help`，读取 `data.command`、`data.subcommand` 和 `data.help`。全局格式参数放在命令前。生成规范时，命令后的 `--format` 控制规范文件格式。

### 存量 Go 模块只读诊断

从任意目录指定一个包含 `go.mod` 的模块根目录。无需 Git、Plumego 依赖或脚手架标记。

```sh
plumego --format json agents diagnose --dir .
plumego --format json agents diagnose --dir . --fail-on error \
  --deny-import internal/service=internal/handler \
  --deny-import internal/domain=internal/storage
```

- 默认 `--fail-on never` 在扫描完成后退出 0。选择 `error` 时错误退出 1，选择 `warning` 时仅有警告退出 2，存在错误仍退出 1。参数或读取失败始终退出 1。CI 应同时保留标准输出中的报告。
- 团队规则左右两侧分别为模块内调用方和被调用方目录，包含子目录，按完整路径段匹配。架构检查仅针对非测试文件的直接导入。默认检查领域层反向依赖装配层或处理器，以及 HTTP、路由和响应处理依赖。
- 报告 `data.version=1`。先看 `project`、`files`、`tests` 和 `nested_modules`，再按 `findings[].code`、`severity`、`file`、`line` 与 `action` 分派任务。文件路径相对模块根，行号从 1 开始。普通 Go 项目无需添加 Plumego。已有应用另用 `plumego doctor` 核对完整布局。
- `current` 是 go.mod 声明的 birdordev 版本，`target` 是 CLI 脚手架固定版本。差异只提示复核，不能推断新旧、兼容性或实际解析版本。检查旧模块路径、缺失依赖、框架替换、应用标记及 Go 版本基线。未解析 go.work、传递依赖或远程版本。
- 对可直接定位的旧导入，`edit.offset` 是从 0 开始的字节偏移。仅在可信副本中按文件分组、偏移倒序校验 `before` 并替换成 `after`。文件已变化时重新扫描。同步审核 go.mod，复扫后再按需执行 `verify` 中的参数数组。测试会执行项目代码，先确认仓库可信。
- 扫描不联网、不运行命令、不写文件。只读取模块声明、应用标记和 Go 源码，每个输入最多 8 MiB。跳过嵌套模块、隐藏目录、下划线目录、vendor、testdata 和 node_modules。拒绝符号链接源码。扫描所有构建标签下的导入，不做类型分析或完整编译。

### Working in a generated application

Run these commands from the application root. Preview is read-only. Review
the Makefile before running commands that execute project code.

```sh
plumego doctor
plumego agents list-modules
plumego agents route --task http_endpoint
plumego agents route --path internal/handler/health.go
plumego agents explain --module app
plumego agents bundle --module app --task http_endpoint_bugfix
plumego agents validate-diff --dry-run
plumego agents validate-diff
plumego agents verify --changed app
```

For an application Go file, `agents route --path` returns the selected file,
its matching source or test when present, AGENTS.md and the Makefile. Paths
must be local regular files under internal or cmd/app. Use task-only routing
for the full application reading list. Reuse a successful full gate on the
same unchanged worktree instead of running it again. When a designated
evaluator runs the final gate, use focused tests while editing and check the
evaluator's result before accepting the revision. A dry run only selects commands.

Each validation command has its own timeout (10 minutes for `validate-diff`, 120 seconds for `verify`). Use `--timeout 30m` for a longer run. Linux and macOS cancel the gate process group on timeout. Other platforms cancel the direct command only. The CLI bounds the wait for inherited output pipes to two seconds after cancellation or command exit.

The application marker `plumego.app.yaml` selects version 1 of the
`standard-service` layout. OpenAPI stays in `plumego.spec.yaml`.
Older generated applications are detected by their framework requirement,
entrypoint and assembly file. The application tasks are `http_endpoint`,
`http_endpoint_bugfix` and `acceptance_tests`. Every application change
selects `make gates`. Before the first commit, the default baseline covers
indexed and untracked files. An explicit base must resolve. Without Git,
run `make gates` directly. For an upgrade, generate a sibling directory
with the new version, compare its go.mod and generated files, then apply
reviewed changes and run the full application gates. Reserve `--force`
for disposable outputs.

The `api` template starts from the same canonical bootstrap and adds a minimal
`x/rest` users resource profile under `internal/resource`. It keeps resource
route wiring explicit in `internal/app/routes.go`; `x/rest` is not part of the
default `canonical` template.

Scenario profiles keep the same canonical bootstrap and add explicit optional
capability wiring. They include runnable scenario routes plus
`internal/scenario/profile.go` capability markers for the selected family:

| Template | Capability profile |
| --- | --- |
| `rest-api` | `x/rest` users resource under `/api/users` |
| `tenant-api` | `x/tenant/resolve`, `x/tenant/policy`, `x/tenant/quota`, `x/tenant/ratelimit` on `/api/models` |
| `gateway` | `x/gateway` loopback proxy under `/edge` |
| `realtime` | `x/websocket` hub metrics under `/realtime/metrics`, plus `x/messaging` marker |
| `ai-service` | offline `x/ai/provider`, `x/ai/session`, and `x/ai/tool` demo under `/ai/demo`, plus `x/ai/streaming` marker |
| `ops-service` | protected `x/observability` metrics under `/ops/metrics` and protected admin boundary summary under `/ops/admin` using `x/observability/ops` DTOs |

These profiles do not install secrets, live provider credentials, hidden
globals, or default `x/observability/devtools` routes.

### Generate Code

```bash
# Generate middleware
plumego generate middleware RateLimit

# Generate REST handlers
plumego generate handler User --methods GET,POST,PUT,DELETE --with-tests

# Generate a model
plumego generate model Invoice --with-validation

# Generate an OpenAPI 3.1 document from a Plumego app route table
plumego generate spec --dir reference/with-rest --format yaml --output openapi.yaml
```

Generated handlers default to `internal/handler`, middleware defaults to
`internal/middleware`, and models default to `internal/domain/<name>`.
`plumego generate spec` uses a temporary helper process so the CLI module does
not import optional OpenAPI generation packages directly. By default it follows
the canonical app layout under `internal/app` and reads optional operation hints
from `plumego.spec.yaml` in the project root. Use `--strict` to require explicit
responses for each supported route with a Plumego version that provides
`GenerateStrict`.

### Development Server

```bash
# Start dev server with hot reload
plumego dev

# Custom port
plumego dev --addr :3000
```

The development dashboard APIs return structured Plumego error responses for
local tooling failures. Public error codes are uppercase stable identifiers, and
default messages avoid exposing local filesystem, parser, build, or `go list`
diagnostics.
Hot reload uses a dependency-free polling watcher. The watcher validates
positive debounce and poll durations, polls every 500ms by default, and remains a
best fit for local projects rather than very large repository trees.

`plumego inspect --auth` accepts the complete `Authorization` header value, for
example `--auth "Bearer <token>"`. Inspect response bodies are capped at 10 MiB;
larger responses fail with a structured error instead of being truncated.

### Add Community Extensions

```bash
plumego add github.com/acme/plumego-cache --version v0.1.0
```

`plumego add <module-path>` resolves the requested module with `go list`,
downloads it with `go mod download`, reads `community-extension.yaml`, validates
the schema contract, runs `go vet ./...`, scans for imports declared in
`forbidden_imports`, and only then runs `go get <module-path>@<version>`.

On success, the command prints a compliance report with `module_path`,
`version`, `manifest_path`, `fields_validated`, `checks_passed`, and
`module_added`. The CLI pins floating queries to the validated version and
checks the selected module after installation. Use a separate consumer module
with `GOWORK=off` and no replacement for that extension. Validation failures
stop before `go get`. On failure, check `go.mod` and `go.sum` before retrying.

## Commands

The v1 CLI surface currently targets these 13 commands:

1. **new** - Create projects from templates
2. **generate** - Generate middleware, handlers, models
3. **add** - Validate and add community extension modules
4. **dev** - Development server with hot reload
5. **check** - Health and security validation
6. **config** - Configuration management
7. **routes** - Route analysis and inspection
8. **migrate** - Offline migration file creation plus runtime migration commands for custom driver builds
9. **test** - Enhanced test runner
10. **build** - Build with optimizations
11. **inspect** - Runtime inspection
12. **serve** - Local static file preview server
13. **version** - Build and version metadata

See module notes: [MODULE.md](./MODULE.md)

`plumego config show` redacts sensitive values by default. Use
`--show-secrets` only for trusted local debugging when raw values are required.
The CLI parser supports common `.env` forms such as `export KEY=value`, quoted
values, and inline comments. Missing `.env` files remain optional, but invalid
env-file syntax is reported by config validation and security checks.

## CI/CD Integration

```yaml
# GitHub Actions example
- name: Install Plumego CLI
  run: |
    cd cmd/plumego
    go build -o $GITHUB_WORKSPACE/bin/plumego .

- name: Health Check
  run: plumego --format json check --dir .

- name: Run Tests
  run: plumego --format json test --race --cover
```

Stable CLI smoke coverage includes generating a canonical project, running
`go mod tidy`, then exercising `plumego build`, `plumego test`, and
`plumego check` against that generated project. Release candidates should also
smoke JSON/YAML command-result output and text help output.

For fast local command-contract feedback, run `go test -short ./commands` from
`cmd/plumego`; this is the fast contract gate and skips the generated-project
smoke path. Full CLI confidence still requires `go test ./...` from
`cmd/plumego`, which includes the slow generated-project smoke layer.

`plumego test --cover` uses a temporary coverage profile by default so it does
not overwrite `coverage.out` in the project root. Use `--coverprofile <path>`
when CI needs to keep the raw profile.

`plumego routes` is a static best-effort analyzer for direct literal route
registrations such as `app.Get("/health", handler)`. It extracts method, path,
handler name, file, and line from direct selector calls with literal string path
arguments. It does not infer route groups, middleware chains, variable-built
paths, wrapper registration helpers, or routes hidden behind factory functions.
It supports sorting by `path` or `method`; route group and middleware filtering
are explicit unsupported options.

`plumego serve` runs a local static file server with signal-aware graceful
shutdown. It is intended for local file previews, not production hosting.

`plumego migrate create` is an offline migration-file generator and works
without a database driver. Runtime operations (`migrate status`, `migrate up`,
and `migrate down`) require a CLI build that imports the target `database/sql`
driver; the bundled source build does not add database driver dependencies. If
the requested driver is not registered, the command fails before opening a
connection or loading migration state. `migrate status` reads the existing
`schema_migrations` table without creating it; `migrate up` and `migrate down`
ensure the table before changing migration state. No-op `up` and `down` results
return the warning envelope with exit code 2.
Runtime commands read `plumego.migrate.yaml` when present, with `driver`,
`db_url`, and `dir` keys. Command flags override config-file values.

## Exit Codes

- `0` = Success
- `1` = General error
- `2` = Warning or degraded result
- `3` = Resource conflict

## License

Same as plumego core - see [LICENSE](../../LICENSE).

### Repository CLI gate

From the repository root, run `make cli-check` for vet and serial race tests.
Unit tests, CLI commands, and each generated-service scenario have separate
60-second test budgets. The gate prints elapsed seconds and exit status for
each stage. Rerun a failed stage by its printed name, for example
`make cli-scenario-GeneratedRESTProjectStrictWorkflow`.
