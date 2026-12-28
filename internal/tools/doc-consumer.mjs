// Build the extracted examples with the same offline module layout as the
// upgrade matrix. Keep proxy files outside the consumer's ./... pattern.
import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { localProxy, modulePath, revision, root, verifySelection } from './local-module.mjs'

const cwd = process.argv[2]
if (!cwd) throw new Error('Expected an extracted example directory')
const dir = mkdtempSync(join(root, '.local/doc-proxy-'))
try {
  const proxy = localProxy(dir)
  const version = proxy.publish(revision('HEAD'))
  const go = (...args) => execFileSync('go', args, { cwd, env: proxy.env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })
  go('mod', 'init', 'example.org/doc-consumer')
  go('mod', 'edit', '-require=' + modulePath + '@' + version)
  go('mod', 'tidy')
  go('build', '-mod=readonly', '-o', '.bin/', './...')
  const selected = JSON.parse(go('list', '-mod=readonly', '-m', '-json', modulePath))
  console.log('Verified archive without replace:', verifySelection(selected, version))
} finally {
  rmSync(dir, { recursive: true, force: true })
}
