import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const repository = fileURLToPath(new URL('../..', import.meta.url))

function workspace(t) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'plumego-make-test-')))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const callLog = join(root, 'calls')
  const env = { ...process.env, PATH: join(root, 'bin') + ':' + process.env.PATH, CALLS: callLog, FAIL_PATTERN: '', GATE_TIMING: '', PLUMEGO_CHECK_BIN: '', MAKEFLAGS: '', MAKEOVERRIDES: '' }
  function write(path, content = '', mode) {
    const destination = join(root, path)
    mkdirSync(dirname(destination), { recursive: true })
    writeFileSync(destination, content, { mode })
  }
  function copy(path) {
    const destination = join(root, path)
    mkdirSync(dirname(destination), { recursive: true })
    cpSync(join(repository, path), destination, { recursive: true })
  }
  function stub(path, body) {
    write(path, '#!/bin/sh\nset -e\n' + body + '\n', 0o755)
  }
  function run(command, args, cwd = root) {
    const result = spawnSync(command, args, { cwd, env, encoding: 'utf8' })
    if (result.error) throw result.error
    assert.notEqual(result.status, null, String(result.signal))
    return { status: result.status, output: result.stdout + result.stderr }
  }
  function make(...args) {
    const success = args.at(-1) !== false
    if (!success) args.pop()
    const { status, output } = run('make', ['--no-print-directory', ...args])
    assert.equal(status === 0, success, output)
    return output
  }
  for (const path of ['Makefile', 'internal/tools/gate-history.mjs', 'internal/tools/gate-timing.mjs', 'internal/tools/task-workflow', '.githooks/pre-push']) copy(path)
  // Keep fixture size independent of historical reviews and task queues.
  for (const path of ['tasks/cards/TEMPLATE.md', 'tasks/milestones/TEMPLATE.md',
    'tasks/milestones/PLAN_TEMPLATE.md', 'tasks/milestones/VERIFY_TEMPLATE.md']) copy(path)
  for (const path of ['tasks/milestones/active', 'tasks/milestones/done', 'tasks/cards/active',
    'specs/change-recipes', 'cmd/plumego', 'website', 'bin']) {
    mkdirSync(join(root, path), { recursive: true })
  }
  stub('internal/tools/check-spec', 'test -f "$1"\nprintf "%s\\n" "$1" >> "$CALLS"')
  stub('bin/codex', 'printf "codex\\n" >> "$CALLS"')
  stub('bin/go', 'printf "%s\\n" "$*" >> "$CALLS"\ncase "$*" in *"$FAIL_PATTERN"*) test -z "$FAIL_PATTERN" || exit 17 ;; esac')
  stub('bin/node', 'if [ "$1" = "--test" ]; then exit 0; fi; exec "' + process.execPath + '" "$@"')
  return {
    root, callLog, env, write, copy, stub, make, run,
    read: (path) => readFileSync(join(root, path), 'utf8'),
    exists: (path) => existsSync(join(root, path)),
    calls: () => readFileSync(callLog, 'utf8').trimEnd().split('\n'),
  }
}

test('formatting skips local artifacts but checks nested Go modules', (t) => {
  const w = workspace(t)
  w.write('.local/cache/broken.go', 'invalid')
  w.write('cmd/plumego/example.go', 'package main\nfunc main(){}\n')
  assert.match(w.make('fmt-check', false), /example\.go/)
  w.make('fmt')
  w.make('fmt-check')
  assert.equal(w.read('.local/cache/broken.go'), 'invalid')
  w.write('broken.go', 'invalid')
  w.make('fmt-check', false)
})

test('local reports preserve stdout and failed results without root artifacts', (t) => {
  const w = workspace(t)
  w.stub('bin/node', 'printf \'{"result":%s}\\n\' "$RESULT"\nexit "$RESULT"')
  for (const target of ['performance', 'performance-tail']) {
    w.env.RESULT = '0'
    assert.equal(w.make(target, 'BASE_DIR=.'), '{"result":0}\n')
    assert.equal(w.read('.local/benchmarks/' + target + '.json'), '{"result":0}\n')
    w.env.RESULT = '1'
    w.make(target, 'BASE_DIR=.', false)
    assert.equal(w.read('.local/benchmarks/' + target + '.json'), '{"result":1}\n')
    assert.ok(!w.exists(target + '.json'))
    delete w.env.RESULT
  }
  w.make('bundle', 'TASK=fix-bug', 'MODULE=router')
  assert.ok(w.calls().at(-1).endsWith('--output ../../.local/agent-bundle.yaml'))
})

test('help lists gate and workflow targets and lint remains phony', (t) => {
  const w = workspace(t)
  const output = w.make()
  for (const target of ['lint', 'new-plan', 'website-sync', 'gates']) assert.ok(output.includes(target))
  w.write('lint')
  assert.match(w.make('-n', 'lint'), /golangci-lint run/)
})

test('milestone artifacts are resolved by ID, active path and done path', (t) => {
  const w = workspace(t)
  const title = 'Storage & IO / retry \\ test'
  w.make('new-milestone', 'N=901', 'TITLE=' + title)
  const [folder] = readdirSync(join(w.root, 'tasks/milestones/active'))
  assert.ok(w.read('tasks/milestones/active/' + folder + '/M-901.md').includes(title))
  w.make('new-plan', 'M=active/' + folder)
  w.make('new-verify', 'M=M-901')
  for (const kind of ['plan', 'verify']) {
    const content = w.read('tasks/milestones/active/' + folder + '/' + kind + '-M-901.md')
    assert.ok(content.includes(title))
    assert.ok(!content.includes('M-XXX'))
  }
  w.make('new-plan', 'M=M-901', false)
  for (const selector of ['active/' + folder, 'M-901', 'active/' + folder + '/M-901.md']) {
    w.make('check-spec', 'M=' + selector)
  }
  w.make('check-plan', 'M=M-901')
  w.make('check-verify', 'M=M-901')
  w.make('milestone', 'M=M-901')
  assert.equal(w.calls().at(-1), 'codex')
  renameSync(join(w.root, 'tasks/milestones/active', folder), join(w.root, 'tasks/milestones/done', folder))
  w.make('check-spec', 'M=M-901')
  w.make('milestone-status', 'M=M-901')
})

test('task cards reject unknown recipes and launch with their declared module', (t) => {
  const w = workspace(t)
  const card = 'tasks/cards/active/9001-sample.md'
  w.make('new-card', 'ID=9001', 'SLUG=sample', 'M=M-901', 'R=missing', false)
  assert.equal(w.exists(card), false)
  w.write('specs/change-recipes/fix-bug.yaml')
  w.make('new-card', 'ID=9001', 'SLUG=sample', 'M=M-901', 'R=fix-bug')
  const rendered = w.read(card)
  assert.match(rendered, /^Milestone: M-901/m)
  w.make('new-card', 'ID=9001', 'SLUG=sample', 'M=M-902', false)
  assert.equal(w.read(card), rendered)
  w.write(card, rendered.replace('Primary Module:', 'Primary Module: core').replaceAll('\n', '\r\n'))
  for (const selector of ['active/9001-sample', 'active/9001-sample.md']) w.make('check-card', 'C=' + selector)
  w.make('run-card', 'C=active/9001-sample.md')
  assert.match(w.calls().at(-2), /agents bundle --task fix-bug --module core/)
  assert.equal(w.calls().at(-1), 'codex')
})

test('missing task inputs fail before invoking external tools', (t) => {
  const w = workspace(t)
  for (const target of ['check-spec', 'check-card', 'new-card', 'new-milestone', 'bundle']) w.make(target, false)
  w.make('check-plan', 'M=invalid', false)
  w.make('run-card', 'C=active/missing', false)
  assert.equal(existsSync(w.callLog), false)
})

test('milestone validation requires the shared gate for active verification', (t) => {
  const w = workspace(t)
  w.copy('internal/tools/check-spec')
  w.make('new-milestone', 'N=901', 'TITLE=Validation')
  const [folder] = readdirSync(join(w.root, 'tasks/milestones/active'))
  w.make('new-verify', 'M=M-901')
  w.make('check-spec', 'M=M-901')
  w.make('check-verify', 'M=M-901')
  const report = 'tasks/milestones/active/' + folder + '/verify-M-901.md'
  w.write(report, w.read(report).replaceAll('make gates', 'go test -race ./...'))
  w.make('check-verify', 'M=M-901', false)
  renameSync(join(w.root, 'tasks/milestones/active', folder), join(w.root, 'tasks/milestones/done', folder))
  w.make('check-verify', 'M=M-901')
})

test('pre-push runs from the repository root and propagates the gate failure', (t) => {
  const w = workspace(t)
  w.stub('bin/git', 'test "$*" = "rev-parse --show-toplevel"\nprintf "%s\\n" "$REPO_ROOT"')
  w.stub('bin/make', 'printf "%s %s\\n" "$PWD" "$*"; exit 23')
  w.env.REPO_ROOT = w.root
  const result = w.run('bash', ['../.githooks/pre-push'], join(w.root, 'website'))
  assert.deepEqual(result, { status: 23, output: w.root + ' pre-push-check\n' })
})

test('the stable snapshot tool is invoked once', (t) => {
  const w = workspace(t)
  w.make('api-check')
  assert.deepEqual(w.calls(), ['run ./internal/checks/extension-api-snapshot -check-stable'])
})

test('a boundary failure stops the gate under parallel make', (t) => {
  const w = workspace(t)
  w.stub('bin/go', `if [ "$1" = test ]; then exit 0; fi
test "$1" = build && test "$2" = -o
bin=$3
shift 3
for pkg in "$@"; do
  name=\${pkg##*/}
  printf '%s\\n' '#!/bin/sh' 'name=\${0##*/}' 'echo "$name $*" >> "$CALLS"' 'if [ "$name" = "$FAIL_PATTERN" ]; then exit 17; fi' > "$bin/$name"
done
chmod +x "$bin"/*`)
  w.env.FAIL_PATTERN = 'cross-extension-deps'
  const failed = w.make('-j4', 'gates', false)
  const history = w.read('.local/quality/history.jsonl').trim().split('\n').map(line => JSON.parse(line))
  assert.deepEqual(history.map(row => row.target), ['check', 'go-gates', 'gates'])
  assert.ok(history.every(row => row.status !== 0))
  assert.ok(!readdirSync(join(w.root, '.local')).some(name => name.startsWith('check.')))
  assert.match(failed, /gate=boundary-check seconds=\d+ status=[1-9]/)
  assert.deepEqual(w.calls().map(s => s.trim()), ['dependency-rules', 'cross-extension-deps'])
  w.env.FAIL_PATTERN = ''
  w.make('boundary-check')
  assert.equal(w.calls().at(-1), 'deprecation-inventory -strict')
  assert.deepEqual(readdirSync(join(w.root, '.local')).filter(s => s.startsWith('boundary.')), [])
})

for (const target of ['go-gates', 'gates']) {
  test(target + ' runs its stages in order and in their owning modules', (t) => {
    const w = workspace(t)
    w.write('reference/sample/go.mod')
    w.stub('bin/go', [
      'case "$1" in',
      '  vet|test) printf "%s %s\\n" "${PWD##*/}" "$*" >> "$CALLS" ;;',
      '  -C) printf "%s\\n" "$*" >> "$CALLS" ;;',
      '  tool) printf "total: (statements) 90.0%%\\n"; printf "coverage verified\\n" >> "$CALLS" ;;',
      '  run) exit 23 ;;',
      '  build) echo "$*" >> "$CALLS"; bin=$3; shift 3; for pkg do printf "#!/bin/sh\\nexit 0\\n" > "$bin/${pkg##*/}"; done; chmod +x "$bin"/* ;;',
      '  *) exit 1 ;;',
      'esac',
    ].join('\n'))
    w.stub('bin/pnpm', 'exit 1')
    w.stub('bin/golangci-lint', 'exit 1')
    const log = w.make('-j4', target, 'COVERAGE_FILE=')
    assert.match(log, /gate=stable-coverage seconds=\d+ status=0/)
    const calls = w.calls()
    const root = basename(w.root)
    assert.equal(calls.shift(), root + ' test ./internal/tools/testdata/performance/tail')
    const build = calls.shift()
    assert.match(build, /^build -o [^ ]+ /)
    assert.equal(build.split(' ').slice(3).length, 12)
    assert.ok(!readdirSync(join(w.root, '.local')).some(name => name.startsWith('check.')))
    assert.deepEqual(calls.slice(0, 4), [
      root + ' vet ./...', '-C reference/sample vet ./...',
      root + ' test -race -timeout 60s ./...', '-C reference/sample test ./...',
    ])
    assert.ok(calls[4]?.startsWith(root + ' test -coverprofile='), calls.join('\n'))
    const serviceTests = '^TestCLI_(GeneratedCanonicalProjectStableWorkflow|GeneratedRESTProjectStrictWorkflow|GenerateSpecWritesJSONAndYAML)$'
    const cli = target === 'gates' ? [
      'plumego vet ./...',
      'plumego test -race -timeout 60s -skip ^TestCLI_ ./...',
      'plumego test -race -timeout 60s -run ^TestCLI_ -skip ' + serviceTests + ' ./...',
      ...['GeneratedCanonicalProjectStableWorkflow', 'GeneratedRESTProjectStrictWorkflow', 'GenerateSpecWritesJSONAndYAML']
        .map(name => 'plumego test -race -timeout 60s -run ^TestCLI_' + name + '$ ./commands'),
    ] : []
    assert.deepEqual(calls.slice(5), ['coverage verified', ...cli])
  })
}

test('reference vet and test visit every standalone reference module', (t) => {
  const w = workspace(t)
  w.write('reference/first/go.mod')
  w.write('reference/second/go.mod')
  w.make('reference-vet', 'reference-test', 'REFERENCE_JOBS=1')
  assert.deepEqual(w.calls(), [
    '-C reference/first vet ./...', '-C reference/second vet ./...',
    '-C reference/first test ./...', '-C reference/second test ./...',
  ])
})

test('coverage only publishes profiles at or above the threshold', (t) => {
  const w = workspace(t)
  w.stub('bin/go', [
    'case "$1" in',
    '  test)',
    '    for arg in "$@"; do',
    '      case "$arg" in -coverprofile=*) printf "mode: set\\n" > "' + '$' + '{arg#-coverprofile=}" ;; esac',
    '    done ;;',
    '  tool) printf "total: (statements) %s%%\\n" "$COVERAGE_PERCENT" ;;',
    'esac',
  ].join('\n'))
  const destination = join(w.root, 'measured.cover')
  w.env.COVERAGE_PERCENT = '89.9'
  w.make('stable-coverage', 'COVERAGE_FILE=' + destination, false)
  assert.equal(existsSync(destination), false)
  w.env.COVERAGE_PERCENT = '90.0'
  w.make('stable-coverage', 'COVERAGE_FILE=' + destination)
  assert.equal(readFileSync(destination, 'utf8'), 'mode: set\n')
})

test('website gates sync once before validation and build', (t) => {
  const w = workspace(t)
  w.stub('bin/git', 'exit 0')
  w.stub('bin/pnpm', 'printf "%s\\n" "$*" >> "$CALLS"')
  w.make('website-gates')
  assert.deepEqual(w.calls(), ['translations:check', 'sync', 'check:site', 'build:site'])
})

test('website gates stop when generation fails', (t) => {
  const w = workspace(t)
  w.stub('bin/git', 'exit 0')
  w.stub('bin/pnpm', 'printf "%s\\n" "$*" >> "$CALLS"\ntest "$*" != sync')
  w.make('website-gates', false)
  assert.deepEqual(w.calls(), ['translations:check', 'sync'])
})

test('website gates stop when regeneration changes an existing diff', (t) => {
  const w = workspace(t)
  w.env.GENERATED_DIFF = join(w.root, 'generated-diff')
  w.write('generated-diff', 'preexisting changes\n')
  w.stub('bin/git', 'test "$*" = "diff HEAD -- website/src/generated"\ncat "$GENERATED_DIFF"')
  w.stub('bin/pnpm', 'printf "%s\\n" "$*" >> "$CALLS"\nif [ "$*" = sync ]; then printf "regenerated\\n" >> "$GENERATED_DIFF"; fi')
  assert.match(w.make('website-gates', false), /Website data is stale\./)
  assert.deepEqual(w.calls(), ['translations:check', 'sync'])
})

test('website sync does not stage generated changes', (t) => {
  const w = workspace(t)
  w.stub('bin/pnpm', 'printf "%s\\n" "$*" >> "$CALLS"')
  w.stub('bin/git', 'echo "unexpected git operation" >&2; exit 1')
  w.make('website-sync')
  assert.deepEqual(w.calls(), ['sync'])
})

test('detailed gate timings retain cache counts and stop on command failure', t => {
  const w = workspace(t)
  w.stub('bin/node', 'exec "' + process.execPath + '" "$@"')
  w.write('reference/first/go.mod')
  w.stub('bin/go', 'printf "ok  sample  (cached)\\n"')
  const report = w.make('reference-test', 'GATE_TIMING=1')
  assert.match(report, /"step":"reference-test\/reference\/first"/)
  assert.match(report, /"passed":1,"cached":1/)
  const command = JSON.parse(w.read('.local/quality/command-timings.jsonl'))
  assert.equal(command.status, 0)
  assert.ok(command.firstOutputMs >= command.spawnedMs && command.ms >= command.firstOutputMs)
  assert.ok(command.cpuMs === null || command.cpuMs >= 0)
  w.make('cli-vet', 'GATE_TIMING=1')
  const latest = w.read('.local/quality/command-timings.jsonl').trim().split('\n').at(-1)
  assert.equal(JSON.parse(latest).step, 'cli-vet')
  assert.equal(w.exists('cmd/plumego/.local'), false)
  w.stub('bin/go', `test "$1" = build
printf '#!/bin/sh\\nexit 7\\n' > "$3/dependency-rules"
chmod +x "$3/dependency-rules"`)
  const failed = w.make('boundary-check', 'GATE_TIMING=1', false)
  assert.match(failed, /"step":"boundary-build".*"status":0/)
  assert.deepEqual(readdirSync(join(w.root, '.local')).filter(s => s.startsWith('boundary.')), [])
  assert.match(failed, /"step":"dependency-rules".*"status":7/)
  assert.doesNotMatch(failed, /"step":"cross-extension-deps"/)
})

test('CLI scenarios report the failing stage and stop before the next build', t => {
  const w = workspace(t)
  w.env.FAIL_PATTERN = 'TestCLI_GeneratedRESTProjectStrictWorkflow'
  const output = w.make('-j4', 'cli-check', false)
  assert.match(output, /gate=cli-scenario-GeneratedRESTProjectStrictWorkflow seconds=\d+ status=[1-9]/)
  assert.ok(w.calls().at(-1).endsWith('^TestCLI_GeneratedRESTProjectStrictWorkflow$ ./commands'))
})
