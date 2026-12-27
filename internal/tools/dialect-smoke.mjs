// Reuse local consumers' locked driver versions in a disposable module.
import { contracts, verifyContracts } from './adapter-contract.mjs'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { cleanHead, localProxy, modulePath, root, verifySelection } from './local-module.mjs'

const commit = cleanHead()
assert.ok(process.argv[2], 'Supply a local consumer with a pinned github.com/go-sql-driver/mysql')
const local = join(root, '.local')
mkdirSync(local, { recursive: true })
const dir = mkdtempSync(join(local, 'plumego-dialects-'))
const read = path => readFileSync(path, 'utf8')
function check(driver, image, port, path, env) {
  const password = randomBytes(32).toString('hex')
  const pg = driver === 'pgx'
  const key = pg ? 'POSTGRES_PASSWORD' : 'MYSQL_ROOT_PASSWORD'
  const docker = (...args) => execFileSync('docker', args, {
    encoding: 'utf8', env: { ...process.env, [key]: password }, timeout: 150000,
  }).trim()
  const id = docker('run', '--rm', '--pull=never', '-d', '-e', key, ...(pg ? [] : ['-e', 'MYSQL_DATABASE=consumer']), '--tmpfs', path,
    '-p', '127.0.0.1::' + port, image)
  try {
    const host = docker('port', id, port + '/tcp')
    assert.match(host, /^127\.0\.0\.1:\d+$/)
    const ready = pg ? 'pg_isready -h 127.0.0.1 -U postgres' : 'mysqladmin ping --protocol=tcp -h127.0.0.1'
    docker('exec', id, 'sh', '-ec', 'for i in $(seq 1 120); do ' + ready + ' >/dev/null 2>&1 && exit 0; sleep 1; done; exit 1')
    const dsn = pg ? 'postgres://postgres:' + password + '@' + host + '/postgres?sslmode=disable&timezone=Asia%2FTokyo'
      : 'root:' + password + '@tcp(' + host + ')/consumer?parseTime=true&loc=UTC'
    const output = execFileSync('go', ['test', '-mod=readonly', '-race', '-count=1', '-timeout=60s', '-json', '.'], {
      cwd: dir, env: { ...env, DRIVER: driver, TEST_DSN: dsn }, encoding: 'utf8',
    })
    const checks = verifyContracts(output, contracts.database)
    assert.equal(cleanHead(), commit)
    console.log(JSON.stringify({ driver, image, commit, checks, passed: true }))
  } finally {
    docker('stop', id)
  }
}

try {
  const { env, publish } = localProxy(dir)
  const version = publish(commit)
  let mod = 'module example.org/consumer\n\ngo 1.26.0\n\nrequire ' + modulePath + ' ' + version + '\n'
  let sums = ''
  for (const [source, driver] of [[join(root, 'reference/with-scheduler'), 'github.com/jackc/pgx/v5'],
    [resolve(process.argv[2]), 'github.com/go-sql-driver/mysql']]) {
    const deps = JSON.parse(execFileSync('go', ['mod', 'edit', '-json'], { cwd: source, env }))
    const pin = deps.Require.find(r => r.Path === driver)?.Version
    assert.ok(pin, 'Missing pinned driver ' + driver)
    mod += 'require ' + driver + ' ' + pin + '\n'
    const sum = read(join(source, 'go.sum'))
    assert.ok(sum.includes(driver + ' ' + pin + ' h1:'))
    sums += sum + '\n'
  }
  writeFileSync(join(dir, 'go.mod'), mod)
  writeFileSync(join(dir, 'go.sum'), sums)
  for (const name of ['dialect_test.go', 'reliability_test.go']) {
    writeFileSync(join(dir, name), read(join(root, 'internal/tools/testdata/consumer', name + '.txt')))
  }
  execFileSync('go', ['test', '-mod=mod', '-race', '-run=^$', '.'], { cwd: dir, env, stdio: 'inherit' })
  verifySelection(JSON.parse(execFileSync('go', ['list', '-m', '-json', modulePath], { cwd: dir, env })), version)
  check('pgx', 'postgres:17-alpine', 5432, '/var/lib/postgresql/data', env)
  check('mysql', 'mysql:8.4', 3306, '/var/lib/mysql', env)
} finally {
  rmSync(dir, { recursive: true, force: true })
}
