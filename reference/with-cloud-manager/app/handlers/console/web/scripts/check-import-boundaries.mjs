import { relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import { appFeatureEntrypoints, featureEntrypoints } from './feature-entrypoints.mjs'
import { firstImportCycle } from './import-cycles.mjs'
import { canImport, importPathViolation, sourceArea } from './import-policy.mjs'
import { consoleSourceFiles, moduleReferences } from './module-references.mjs'
import { consoleImportResolver, loadsRuntimeModule, modulePath } from './resolve-import.mjs'

const root = fileURLToPath(new URL('../', import.meta.url))
const source = resolve(root, 'src')
const config = resolve(root, 'tsconfig.json')
const project = ts.getParsedCommandLineOfConfigFile(config, {}, {
  ...ts.sys,
  onUnRecoverableConfigFileDiagnostic(error) {
    throw new Error(ts.flattenDiagnosticMessageText(error.messageText, '\n'))
  },
})

const resolveImport = await consoleImportResolver(root, project.options)
const runtimeImports = new Map()
let violations = 0

function report(message) {
  console.error(message)
  violations++
}

for (const entry of [...featureEntrypoints, ...appFeatureEntrypoints]) {
  if (!ts.sys.fileExists(resolve(source, 'features', entry))) report(`module entry does not exist: ${entry}`)
}

for (const file of consoleSourceFiles(source)) {
  const from = sourceArea(source, file)
  if (!from) continue
  const parsed = ts.createSourceFile(file, ts.sys.readFile(file), ts.ScriptTarget.Latest, true)
  const dependencies = []
  runtimeImports.set(file, dependencies)
  for (const { name, line, kind } of moduleReferences(parsed)) {
    const location = `${relative(root, file)}:${line}`
    if (!name) {
      report(`${location} module path must be an explicit string literal`)
      continue
    }

    const dependency = await resolveImport(name, file, kind)
    const target = dependency && sourceArea(source, dependency)
    const pathViolation = importPathViolation(from, target, modulePath(name))
    if (pathViolation) report(`${location} import "${name}" ${pathViolation}`)
    if (!target) continue
    if (!canImport(from, target, kind)) report(`${location} import "${name}" crosses a module boundary`)
    if (kind === 'static' && loadsRuntimeModule(name)) dependencies.push(dependency)
  }
}

const cycle = firstImportCycle(runtimeImports)
if (cycle) report(`detected a static runtime import cycle: ${cycle.map((file) => relative(root, file)).join(' -> ')}`)
if (violations) process.exitCode = 1
