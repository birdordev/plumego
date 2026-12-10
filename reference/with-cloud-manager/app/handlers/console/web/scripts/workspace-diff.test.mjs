import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'

const source = readFileSync(new URL('../src/features/local-runtime/files/workspace-diff.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.ESNext },
})
const { normalizeWorkspaceText, workspaceDraftText, workspaceTextDiff } =
  await import('data:text/javascript,' + encodeURIComponent(outputText))

test('reports disjoint edits with original and draft line numbers', () => {
  assert.deepEqual(workspaceTextDiff('header\nold\nkeep\nremove\nfooter\n', 'header\nnew\nkeep\nfooter\n'), [
    { kind: 'removed', line: 2, content: 'old\n' },
    { kind: 'added', line: 2, content: 'new\n' },
    { kind: 'removed', line: 4, content: 'remove\n' },
  ])
})

test('counts exact line endings, empty documents, and UTF-8 content', () => {
  assert.deepEqual(workspaceTextDiff('網站\r\n', '網站'), [
    { kind: 'removed', line: 1, content: '網站\r\n' },
    { kind: 'added', line: 1, content: '網站' },
  ])
  assert.deepEqual(workspaceTextDiff('', '\n'), [{ kind: 'added', line: 1, content: '\n' }])
  assert.deepEqual(workspaceTextDiff('', ''), [])
})

test('keeps uniform original line endings when translating the textarea value to bytes', () => {
  assert.equal(normalizeWorkspaceText('A\r\nB\rC\n'), 'A\nB\nC\n')
  assert.equal(workspaceDraftText('A\r\nB\r\n', 'A\nC\n'), 'A\r\nC\r\n')
  assert.equal(workspaceDraftText('A\rB\r', 'A\nC\n'), 'A\rC\r')
  assert.equal(workspaceDraftText('A\r\nB\n', 'A\nC\n'), 'A\nC\n')
})

test('uses full-version comparison when the changed range exceeds its budget', () => {
  assert.equal(workspaceTextDiff('old\n'.repeat(900), 'new\n'.repeat(900)), undefined)
  assert.equal(workspaceTextDiff('', 'new\n'.repeat(4100)), undefined)
  const prefix = 'same\n'.repeat(4100)
  assert.deepEqual(workspaceTextDiff(prefix + 'A', prefix + 'B'), [
    { kind: 'removed', line: 4101, content: 'A' },
    { kind: 'added', line: 4101, content: 'B' },
  ])
})
