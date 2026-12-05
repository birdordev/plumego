import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { test } from 'node:test'
import ts from 'typescript'
import { firstImportCycle } from './import-cycles.mjs'
import { canImport, importPathViolation, sourceArea } from './import-policy.mjs'
import { consoleSourceFiles, moduleReferences } from './module-references.mjs'
import { consoleImportResolver, loadsRuntimeModule, modulePath } from './resolve-import.mjs'

test('distinguishes static runtime imports, type references, and lazy loading', () => {
  const source = ts.createSourceFile('example.tsx', [
    "import { Component, type Props } from './component'",
    "import { type Model } from './model'",
    "export type { Input } from './input'",
    "type Raw = import('./raw').Raw",
    "export { format } from './format'",
    "const load = () => import(`./page`)",
    "import type { Route } from './route'",
    "export { type Receipt } from './receipt'",
  ].join('\n'), ts.ScriptTarget.Latest, true)

  assert.deepEqual(moduleReferences(source), [
    { name: './component', line: 1, kind: 'static' },
    { name: './model', line: 2, kind: 'static' },
    { name: './input', line: 3, kind: 'type' },
    { name: './raw', line: 4, kind: 'type' },
    { name: './format', line: 5, kind: 'static' },
    { name: './page', line: 6, kind: 'dynamic' },
    { name: './route', line: 7, kind: 'type' },
    { name: './receipt', line: 8, kind: 'static' },
  ])
})

test('recognizes dynamic paths that cannot be validated line by line', () => {
  const source = ts.createSourceFile('example.ts', [
    "const load = (name: string) => import('./pages/' + name)",
    "const modules = import.meta.glob('./pages/*.tsx')",
  ].join('\n'), ts.ScriptTarget.Latest, true)

  assert.deepEqual(moduleReferences(source), [
    { name: undefined, line: 1, kind: 'dynamic' },
    { name: undefined, line: 2, kind: 'dynamic' },
  ])
})

test('shared reuse is not a cycle; a real cycle is located in import order', () => {
  const graph = new Map([
    ['main', ['page', 'api']],
    ['page', ['api']],
    ['api', ['shared']],
  ])

  assert.equal(firstImportCycle(graph), undefined)
  graph.set('shared', ['page'])
  assert.deepEqual(firstImportCycle(graph), ['page', 'api', 'shared', 'page'])
})

const sourceRoot = resolve('src')
const area = (path) => sourceArea(sourceRoot, resolve(sourceRoot, path))
const allowed = (from, to, kind = 'static') => canImport(area(from), area(to), kind)

test('the app layer may assemble business features; shared layers cannot import upward', () => {
  assert.equal(allowed('main.tsx', 'app/App.tsx'), true)
  assert.equal(allowed('main.tsx', 'features/assets/inventory/AssetsPage.tsx'), false)
  assert.equal(allowed('app/App.tsx', 'features/session/login/LoginPage.tsx'), true)
  assert.equal(allowed('app/App.tsx', 'features/assets/inventory/AssetsPage.tsx', 'dynamic'), false)
  assert.equal(allowed('features/assets/inventory/AssetsPage.tsx', 'shared/components/FeatureBoundary.tsx'), true)
  assert.equal(allowed('features/assets/inventory/AssetsPage.tsx', 'app/App.tsx'), false)
  assert.equal(allowed('shared/components/Thing.tsx', 'features/session/client.ts'), false)
  assert.equal(area('../src-legacy/main.tsx'), undefined)
})

test('routes lazy-load pages or lists; the workspace wires itself through registered entrypoints', () => {
  const route = 'app/routes/resources.ts'
  assert.equal(allowed(route, 'features/assets/inventory/AssetsPage.tsx', 'dynamic'), true)
  assert.equal(allowed(route, 'features/assets/inventory/AssetsPage.tsx'), false)
  assert.equal(allowed(route, 'features/assets/inventory/AssetsPage.tsx', 'type'), false)
  assert.equal(allowed(route, 'features/assets/inventory/collection.ts', 'dynamic'), true)
  assert.equal(allowed(route, 'features/assets/inventory/collection.ts'), false)
  assert.equal(allowed(route, 'features/assets/inventory/collection.ts', 'type'), false)
  assert.equal(allowed(route, 'features/assets/inventory/api.ts', 'dynamic'), false)
  const workspace = 'app/workspace/WorkspaceBatch.tsx'
  assert.equal(allowed(workspace, 'features/batches/BatchPage.tsx', 'dynamic'), true)
  assert.equal(allowed(workspace, 'features/batches/BatchPage.tsx', 'type'), true)
  assert.equal(allowed(workspace, 'features/batches/BatchPage.tsx'), false)
  assert.equal(allowed(workspace, 'features/batches/request/selection-format.ts'), true)
  assert.equal(allowed(workspace, 'features/batches/receipt/api.ts', 'dynamic'), false)
})

test('business domains may share implementations; cross-domain imports only reach registered entrypoints', () => {
  const assets = 'features/assets/inventory/AssetsPage.tsx'
  assert.equal(allowed(assets, 'features/assets/instances/row-actions.ts'), true)
  assert.equal(allowed(assets, 'features/operations/forms/OperationForm.tsx'), true)
  assert.equal(allowed(assets, 'features/operations/detail/OperationPanel.tsx'), false)
  assert.equal(allowed(assets, 'features/operations/detail/review/schema.ts', 'type'), false)
  assert.equal(allowed(assets, 'features/catalog/launch/attempts.ts'), false)
})

test('nearby imports stay relative within a feature and deeper or cross-module imports require the alias', () => {
  const from = area('features/assets/inventory/export/api.ts')
  const filters = area('features/assets/inventory/filters.ts')
  const labels = area('features/assets/labels.ts')
  const session = area('features/session/client.ts')
  const i18n = area('shared/i18n/runtime.ts')

  assert.equal(importPathViolation(from, filters, '../filters'), undefined)
  assert.match(importPathViolation(from, labels, '../../labels'), /deep relative/)
  assert.equal(importPathViolation(from, labels, '@/features/assets/labels'), undefined)
  assert.equal(importPathViolation(from, session, '@/features/session/client'), undefined)
  assert.equal(importPathViolation(from, i18n, '@/shared/i18n/runtime'), undefined)
  assert.match(importPathViolation(from, undefined, '@/shared/missing'), /does not resolve/)
  assert.match(importPathViolation(area('features/assets/labels.ts'), session, '../session/client'), /across modules/)
  assert.match(importPathViolation(area('main.tsx'), area('app/bootstrap.tsx'), './app/bootstrap'), /across modules/)
})

test('the project alias resolves to the same files and enforces the same feature boundary', () => {
  const config = ts.getParsedCommandLineOfConfigFile(resolve('tsconfig.json'), {}, {
    ...ts.sys,
    onUnRecoverableConfigFileDiagnostic(error) {
      assert.fail(ts.flattenDiagnosticMessageText(error.messageText, '\n'))
    },
  })
  const file = resolve(sourceRoot, 'features/assets/inventory/export/api.ts')
  const resolveImport = (name) => ts.resolveModuleName(name, file, config.options, ts.sys).resolvedModule?.resolvedFileName

  const session = resolveImport('@/features/session/client')
  assert.ok(session)
  assert.equal(session, resolveImport('../../../session/client'))
  assert.equal(canImport(sourceArea(sourceRoot, file), sourceArea(sourceRoot, session), 'static'), true)

  const privateAPI = resolveImport('@/features/operations/detail/review/schema')
  assert.ok(privateAPI)
  for (const kind of ['static', 'dynamic', 'type']) {
    assert.equal(canImport(sourceArea(sourceRoot, file), sourceArea(sourceRoot, privateAPI), kind), false)
  }
})

test('alternative path spellings cannot bypass the console import convention', () => {
  const from = area('features/assets/inventory/export/api.ts')
  const labels = area('features/assets/labels.ts')
  const filters = area('features/assets/inventory/filters.ts')

  for (const name of ['./../../labels', '.././../labels', '../shape/../../labels']) {
    assert.match(importPathViolation(from, labels, name), /deep relative/, name)
  }
  assert.match(importPathViolation(from, filters, './../filters'), /canonical relative/)
  assert.match(importPathViolation(from, labels, '@/features/assets/inventory/../labels'), /canonical alias/)
  assert.match(importPathViolation(from, undefined, '/src/features/operations/detail/review/schema.ts'), /root-relative/)
  assert.match(importPathViolation(from, undefined, '..\\other'), /forward slashes/)
  assert.match(importPathViolation(from, undefined, './missing.css'), /inside the console source tree/)
  assert.equal(importPathViolation(from, undefined, '@tanstack/react-query'), undefined)
  assert.equal(importPathViolation(from, undefined, 'virtual:console-locales'), undefined)
})

test('uses Vite file identities for stylesheet, queried, and JavaScript imports', async () => {
  const root = resolve('.')
  const config = ts.getParsedCommandLineOfConfigFile(resolve(root, 'tsconfig.json'), {}, ts.sys)
  const resolveImport = await consoleImportResolver(root, config.options)
  const main = resolve(sourceRoot, 'main.tsx')
  const stylesheet = await resolveImport('./app/styles.css', main, 'static')
  assert.equal(stylesheet, resolve(sourceRoot, 'app/styles.css'))
  assert.equal(await resolveImport('@/app/styles.css', main, 'static'), stylesheet)
  assert.match(importPathViolation(area('main.tsx'), sourceArea(sourceRoot, stylesheet), './app/styles.css'), /across modules/)

  const importer = resolve(sourceRoot, 'features/assets/inventory/export/api.ts')
  const name = '@/features/operations/detail/review/schema.ts?raw'
  const privateSchema = await resolveImport(name, importer, 'static')
  assert.equal(privateSchema, resolve(sourceRoot, 'features/operations/detail/review/schema.ts'))
  assert.equal(canImport(sourceArea(sourceRoot, importer), sourceArea(sourceRoot, privateSchema), 'static'), false)
  assert.equal(modulePath(name), '@/features/operations/detail/review/schema.ts')
  assert.equal(loadsRuntimeModule(name), false)
  assert.equal(loadsRuntimeModule('./worker.ts?worker&inline'), false)
  assert.equal(loadsRuntimeModule('./schema.ts?cache=2'), true)
  assert.equal(loadsRuntimeModule('./schema.ts#section?raw'), true)

  const matcher = await resolveImport('@/shared/i18n/match-locale.mjs', main, 'static')
  assert.equal(matcher, resolve(sourceRoot, 'shared/i18n/match-locale.mjs'))
  assert.ok(consoleSourceFiles(sourceRoot).includes(matcher))
  assert.equal(await resolveImport(name, matcher, 'static'), privateSchema)
  assert.equal(canImport(sourceArea(sourceRoot, matcher), sourceArea(sourceRoot, privateSchema), 'static'), false)
})
