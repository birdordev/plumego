import { isAbsolute, relative, sep } from 'node:path'
import { appFeatureEntrypoints, featureEntrypoints } from './feature-entrypoints.mjs'

const layers = {
  entry: new Set(['app']),
  app: new Set(['app', 'features', 'shared']),
  features: new Set(['features', 'shared']),
  shared: new Set(['shared']),
}

export function sourceArea(source, file) {
  const path = relative(source, file)
  if (path === '..' || path.startsWith('..' + sep) || isAbsolute(path)) return
  const [layer, ...parts] = path.split(sep)
  return parts.length ? { layer, parts } : { layer: 'entry', parts: [] }
}

export function importPathViolation(from, to, name) {
  if (name.startsWith('/')) return 'uses a root-relative path; use the @/ alias'
  if (name.includes('\\')) return 'must use forward slashes in module paths'

  const [prefix, ...parts] = name.split('/')
  const usesAlias = prefix === '@' && parts.length > 0
  const usesRelativePath = prefix === '.' || prefix === '..'
  if (usesAlias || usesRelativePath) {
    const parents = parts.filter((part) => part === '..').length + Number(prefix === '..')
    if (usesRelativePath && parents > 1) return 'uses a deep relative path; use the @/ alias'
    if (parts.some((part) => part === '' || part === '.' || part === '..')) {
      return usesAlias ? 'must use a canonical alias path' : 'must use a canonical relative path'
    }
  }
  if (usesAlias) return to ? undefined : 'does not resolve to a console source module'
  if (usesRelativePath && !to) return 'must resolve to a file inside the console source tree'
  if (!to) return

  const crossesLayer = from.layer !== to.layer
  const crossesFeature = from.layer === 'features' && from.parts[0] !== to.parts[0]
  if (crossesLayer || crossesFeature) return 'must use the @/ alias across modules'
}

export function canImport(from, to, kind) {
  if (!layers[from.layer]?.has(to.layer)) return false
  if (to.layer !== 'features') return true

  const target = to.parts.join('/')
  if (from.layer === 'features') {
    return from.parts[0] === to.parts[0] || featureEntrypoints.has(target)
  }
  if (featureEntrypoints.has(target) || appFeatureEntrypoints.has(target)) return true
  if (from.parts[0] === 'routes' && kind === 'dynamic') {
    const file = to.parts.at(-1)
    return file.endsWith('Page.tsx') || file === 'collection.ts'
  }
  return from.parts[0] === 'workspace' && target === 'batches/BatchPage.tsx' && (kind === 'dynamic' || kind === 'type')
}
