import type { ComponentProps } from 'react'
import { consoleLocale, localeQueryKey } from '../i18n/runtime'

export type WorkspaceLink<View extends string> = (view: View, filters?: string) =>
  Pick<ComponentProps<'a'>, 'href' | 'onClick'>

export const filterPrefix = 'filter.'
export const tenantProjectsView = 'tenant-projects'
export const tenantTabQuery = 'tenant-tab'

export function tenantProjectsHref() {
  const url = new URL(window.location.href)
  const query = new URLSearchParams({ view: tenantProjectsView })
  const tab = url.searchParams.get(tenantTabQuery)
  if (url.searchParams.get('view') === tenantProjectsView && tab) query.set(tenantTabQuery, tab)
  if (url.searchParams.has(localeQueryKey)) query.set(localeQueryKey, consoleLocale)
  url.search = query.toString()
  url.hash = ''
  return url.href
}

export function workspaceHref(project: string, view: string, filters = '') {
  const url = new URL(window.location.href)
  const query = new URLSearchParams({ project, view })
  if (url.searchParams.has(localeQueryKey)) query.set(localeQueryKey, consoleLocale)
  for (const [name, value] of new URLSearchParams(filters)) query.set(filterPrefix + name, value)
  url.search = query.toString()
  url.hash = ''
  return url.href
}
