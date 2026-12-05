import { isAbsolute } from 'node:path'
import ts from 'typescript'
import { BuildEnvironment, createIdResolver, resolveConfig } from 'vite'

const assetQueries = ['raw', 'url', 'worker', 'sharedworker']

export function modulePath(specifier) {
  const suffix = specifier.search(/[?#]/)
  return suffix > 0 ? specifier.slice(0, suffix) : specifier
}

export function loadsRuntimeModule(specifier) {
  const suffix = specifier.slice(modulePath(specifier).length)
  if (!suffix.startsWith('?')) return true
  const parameters = new URLSearchParams(suffix.slice(1).split('#', 1)[0])
  return !assetQueries.some((assetQuery) => parameters.has(assetQuery))
}

export async function consoleImportResolver(root, options) {
  const config = await resolveConfig({ root }, 'build')
  const environment = new BuildEnvironment('client', config)
  const resolveRuntime = createIdResolver(config)
  const cache = ts.createModuleResolutionCache(root, (path) => path, options)

  return async (specifier, importer, kind) => {
    if (kind === 'type') {
      const { resolvedModule } = ts.resolveModuleName(specifier, importer, options, ts.sys, cache)
      if (resolvedModule) return resolvedModule.resolvedFileName
    }
    const id = await resolveRuntime(environment, specifier, importer)
    if (id && isAbsolute(id)) return modulePath(id)
  }
}
