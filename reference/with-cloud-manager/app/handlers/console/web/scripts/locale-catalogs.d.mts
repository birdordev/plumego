import type { LocaleResource } from './locale-registry.mjs'

export function loadLocaleCatalogs(resources: readonly LocaleResource[]): {
  startupMessages: ReadonlyMap<string, Readonly<Record<string, string>>>
  businessMessages: ReadonlyMap<string, number>
  layout: ReadonlyMap<string, ReadonlyMap<string, number>>
}
