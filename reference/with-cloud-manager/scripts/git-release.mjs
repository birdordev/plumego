// 仅提取指定提交中的单个普通文件，不检出、不执行仓库脚本。
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { closeSync, fsyncSync, openSync, unlinkSync, writeFileSync } from 'node:fs'
import { isAbsolute } from 'node:path'

const [repo, commit, file, output, ...extra] = process.argv.slice(2)
const limit = 256 * 1024 * 1024
function git(...args) {
  return execFileSync('git', ['--no-replace-objects', '--literal-pathspecs', '-C', repo, ...args], {
    env: { PATH: process.env.PATH, GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_GLOBAL: '/dev/null', GIT_NO_LAZY_FETCH: '1' },
    maxBuffer: limit, timeout: 60000, stdio: ['ignore', 'pipe', 'pipe'],
  })
}
try {
  if (extra.length || !isAbsolute(repo) || !isAbsolute(output) || !/^[a-f0-9]{40}$/u.test(commit) ||
    !file || !file.split('/').every(part => /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/u.test(part))) throw Error()
  if (git('cat-file', '-t', commit).toString() !== 'commit\n') throw Error()
  const entry = git('ls-tree', '-z', commit, '--', file).toString()
  const match = /^100(?:644|755) blob ([a-f0-9]{40})\t([^\0]+)\0$/u.exec(entry)
  if (!match || match[2] !== file) throw Error()
  const size = Number(git('cat-file', '-s', match[1]))
  if (!Number.isSafeInteger(size) || size < 1 || size > limit) throw Error()
  const content = git('cat-file', 'blob', match[1])
  if (content.length !== size || createHash('sha1').update('blob ' + size + '\0').update(content).digest('hex') !== match[1]) throw Error()
  const sha256 = createHash('sha256').update(content).digest('hex')
  const fd = openSync(output, 'wx', 0o600)
  try {
    try { writeFileSync(fd, content); fsyncSync(fd) } finally { closeSync(fd) }
  } catch (error) { unlinkSync(output); throw error }
  console.log(JSON.stringify({ commit, sha256, size }))
} catch {
  console.error('提取失败，请核对受信仓库绝对路径、完整提交号、普通文件路径及未占用的绝对输出路径。')
  process.exitCode = 1
}
