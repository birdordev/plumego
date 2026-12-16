import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'
import { translate } from '@/shared/i18n/runtime'
import { postgresDatabase } from './postgres-schema'
import { postgresEffective, postgresGrant, postgresMembership, postgresRole } from './postgres-access-schema'

const page = z.union([
  z.strictObject({ databases: z.array(postgresDatabase).max(50), more: z.boolean() }),
  z.strictObject({ databases: z.null(), roles: z.array(postgresRole).max(50), more: z.boolean() }),
  z.strictObject({ databases: z.null(), grants: z.array(postgresGrant).max(50), more: z.boolean() }),
  z.strictObject({ databases: z.null(), memberships: z.array(postgresMembership).max(50), more: z.boolean() }),
  z.strictObject({ databases: z.null(), effective: z.array(postgresEffective).max(50), more: z.boolean() }),
])

export type CatalogSelection = { view: 'databases' | 'roles' | 'memberships' } | { view: 'grants' | 'effective'; database_oid: number; database_name: string }
const state = z.discriminatedUnion('status', [
  z.strictObject({ id: z.string(), expires_at: time, status: z.enum(['pending', 'claimed', 'unavailable']) }),
  z.strictObject({ id: z.string(), expires_at: time, status: z.literal('ready'), page }),
])

export type PostgresCatalogPage = z.infer<typeof page> & { id: string }

export async function loadPostgresCatalog(connector: string, instance: string, selection: CatalogSelection, filter: string, previous: string | undefined,
  signal: AbortSignal): Promise<PostgresCatalogPage> {
  const active = AbortSignal.any([signal, AbortSignal.timeout(30_000)])
  const target = connector + '/postgres-catalog/reads'
  let result = await request(target, { method: 'POST', body: JSON.stringify({ instance, ...selection, filter, previous }), signal: active }, state)
  const readURL = target + '/' + encodeURIComponent(result.id)
  while (result.status === 'pending' || result.status === 'claimed') {
    await waitForCatalog(active)
    result = await request(readURL, { signal: active }, state)
  }
  if (result.status !== 'ready' ||
      (selection.view === 'databases' && !result.page.databases) ||
      (selection.view === 'roles' && !('roles' in result.page)) ||
      (selection.view === 'grants' && !('grants' in result.page)) ||
      (selection.view === 'memberships' && !('memberships' in result.page)) ||
      (selection.view === 'effective' && !('effective' in result.page))) {
    throw new Error(translate('postgres_inventory.catalog_unavailable'))
  }
  return { ...result.page, id: result.id }
}

function waitForCatalog(signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    if (signal.aborted) {
      reject(signal.reason)
      return
    }
    const timer = window.setTimeout(() => {
      signal.removeEventListener('abort', cancel)
      resolve()
    }, 650)
    function cancel() {
      window.clearTimeout(timer)
      reject(signal.reason)
    }
    signal.addEventListener('abort', cancel, { once: true })
  })
}
