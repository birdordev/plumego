import { request } from '@/features/session/client'
import { projectURL } from '@/features/session/project'
import { assetPageSchema } from './schema'
import type { Asset } from './types'

export async function findEditableAsset({ account, region }: Asset, id: string, kind: string, signal: AbortSignal) {
  const query = new URLSearchParams({ kind, account, region, q: id, limit: '100' })
  const page = await request(projectURL() + '/assets?' + query, { signal }, assetPageSchema)

  return page.items.find((item) => item.id === id && item.kind === kind &&
    item.account === account && item.region === region && item.inventory_state === 'observed' && item.ownership_revision > 0)
}
