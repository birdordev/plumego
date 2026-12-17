import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { promisify } from 'node:util'

test('登记仅允许 Kiri，验证实际配额，保护现有标记卷', async t => {
  const root = await mkdtemp(join(tmpdir(), 'ki-'))
  const socket = join(root, 's')
  const cmd = fileURLToPath(new URL('kiri-site.mjs', import.meta.url))
  let engine = 'docker'
  let volume = null
  const server = createServer(async (req, res) => {
    if (!volume && req.url === '/volumes/plumego-kiri-identity') {
      const recorded = await readFile(join(root, 'record'), 'utf8').catch(() => '')
      if (recorded) {
        const [id, limit] = recorded.trim().split('\n')
        volume = { Name: 'plumego-kiri-identity', Driver: 'local', Scope: 'local',
          CreatedAt: '2026-01-01T00:00:00Z', Labels: Object.fromEntries([id, limit].map(value => value.split('='))) }
      }
    }
    const data = req.url === '/info' ? { ID: engine, KiriVersion: '0.3.3', DefaultRuntime: 'kiri',
      OperatingSystem: 'Kiri', OSType: 'linux' } : volume
    res.writeHead(data ? 200 : 404)
    res.end(JSON.stringify(data))
  })
  t.after(async () => {
    server.close()
    await rm(root, { recursive: true, force: true })
  })
  await new Promise((resolve, reject) => server.once('error', reject).listen(socket, resolve))
  const run = (...args) => promisify(execFile)(process.execPath, [cmd, args[0], socket, ...args.slice(1)],
    { env: { PATH: root, HOME: root } })
  await assert.rejects(run('status'))
  engine = 'kiri'
  await assert.rejects(run('status'), e => JSON.parse(e.stdout).enrolled === false)
  await writeFile(join(root, 'docker'), '#!/bin/sh\n[ "$3" = run ] || exit 45\nprintf "max 100000\\nmax\\n"\n', { mode: 0o700 })
  await assert.rejects(run('enroll', 'sha256:' + 'a'.repeat(64)))
  volume = { Name: 'plumego-kiri-identity', Driver: 'local', Scope: 'local',
    CreatedAt: '2026-01-01T00:00:00Z', Labels: { 'dev.plumego.kiri.instance': 'c'.repeat(64),
      'dev.plumego.kiri.limits': '0.3.3' } }
  const { stdout } = await run('status')
  assert.equal(JSON.parse(stdout).limits_probed, true)
  assert.equal(stdout.includes('c'.repeat(64)), false)
  await assert.rejects(run('enroll'))
  volume = null
  await writeFile(join(root, 'docker'), `#!/bin/sh
set -eu
[ "$1" = --host ]
[ "$2" = "unix://$HOME/s" ]
case "$3" in
  run) printf "50000 100000\\n134217728\\n" ;;
  volume) [ "$4" = create ]; printf "%s\\n%s\\n" "$6" "$8" > "$HOME/record" ;;
  *) exit 47 ;;
esac
`)
  const result = await run('enroll', 'sha256:' + 'a'.repeat(64))
  assert.equal(JSON.parse(result.stdout).limits_probed, true)
  assert.match(volume.Labels['dev.plumego.kiri.instance'], /^[a-f0-9]{64}$/)
})
