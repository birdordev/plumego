import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'

const source = readFileSync(new URL('../src/features/local-runtime/files/workspace-file-digest.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.ESNext },
})
const { workspaceFileSHA256 } = await import('data:text/javascript,' + encodeURIComponent(outputText))

test('matches SHA-256 for padding boundaries, aligned reads and multi-slice input', async () => {
  const signal = new AbortController().signal
  for (const size of [0, 1, 55, 56, 63, 64, 65, 127, 1024 * 1024, 3 * 1024 * 1024 + 56]) {
    const bytes = randomBytes(size)
    const file = new Blob([bytes])
    const ranges = []
    const slice = file.slice.bind(file)
    file.arrayBuffer = () => assert.fail('upload digest must use bounded reads')
    file.slice = (start, end) => {
      assert.ok(end - start <= 1024 * 1024)
      ranges.push([start, end])
      return slice(start, end)
    }
    const progress = []
    const digest = await workspaceFileSHA256(file, signal, (end) => progress.push(end))
    assert.equal(digest, createHash('sha256').update(bytes).digest('hex'), 'length ' + size)
    assert.deepEqual(progress, ranges.map(([, end]) => end))
    assert.equal(ranges.length, Math.ceil(size / (1024 * 1024)))
  }
})

test('cancelling digest preparation prevents another read or completed digest', async () => {
  const controller = new AbortController()
  const file = new Blob([new Uint8Array(3 * 1024 * 1024)])
  const slice = file.slice.bind(file)
  let reads = 0
  file.slice = (...args) => { reads++; return slice(...args) }
  await assert.rejects(workspaceFileSHA256(file, controller.signal, () => { controller.abort() }), { name: 'AbortError' })
  assert.equal(reads, 1)
})
