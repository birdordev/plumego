import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdtempSync, writeFileSync, readFileSync, symlinkSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

test('固定提交导出拒绝符号链接、浮动引用和覆盖写入', t => {
  const dir = mkdtempSync(join(tmpdir(), 'cm-release-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', ['-C', dir, ...args], { encoding: 'utf8' }).trim()
  git('init','-q')
  writeFileSync(join(dir,'index.js'), 'old')
  symlinkSync('index.js',join(dir,'link'))
  git('add','index.js','link')
  git('-c','user.name=test','-c','user.email=test@example.invalid','-c','commit.gpgSign=false','commit','-qm','测试')
  const id = git('rev-parse','HEAD')
  writeFileSync(join(dir,'index.js'), 'new')
  const output = join(dir,'out.js')
  const run = (ref, name) => spawnSync(process.execPath, [fileURLToPath(new URL('git-release.mjs',import.meta.url)), dir, ref, name, output])
  for (const args of [['HEAD','index.js'],[id,'link'],[id,'../index.js']]) assert.equal(run(...args).status, 1)
  const result = run(id,'index.js')
  assert.equal(result.status, 0)
  assert.equal(JSON.parse(result.stdout).commit,id)
  assert.equal(readFileSync(output,'utf8'),'old')
  assert.equal(statSync(output).mode & 0o077,0)
  assert.equal(run(id,'index.js').status, 1)
})
