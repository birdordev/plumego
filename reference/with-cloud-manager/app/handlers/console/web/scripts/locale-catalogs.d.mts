import type { LocaleResource } from './locale-registry.mjs'

export function readCatalog(url: URL): Record<string, unknown>

export function loadLocaleCatalogs(resources: readonly LocaleResource[]): {
  startupMessages: ReadonlyMap<string, Readonly<Record<string, string>>>
  businessMessages: ReadonlyMap<string, number>
  layout: ReadonlyMap<string, ReadonlyMap<string, number>>
}
