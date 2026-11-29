import type { ComponentProps } from 'react'
import { carryConsoleLocale } from '../i18n/runtime'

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
  carryConsoleLocale(url.searchParams, query)
  url.search = query.toString()
  url.hash = ''
  return url.href
}

export function workspaceHref(project: string, view: string, filters = '') {
  const url = new URL(window.location.href)
  const query = new URLSearchParams({ project, view })
  carryConsoleLocale(url.searchParams, query)
  for (const [name, value] of new URLSearchParams(filters)) query.set(filterPrefix + name, value)
  url.search = query.toString()
  url.hash = ''
  return url.href
}
