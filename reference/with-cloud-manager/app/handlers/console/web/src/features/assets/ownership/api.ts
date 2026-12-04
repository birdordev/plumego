import { z } from 'zod'
import { request } from '@/features/session/client'
import type { Asset } from '../types'

const receipt = z.object({ project: z.string().min(1), revision: z.number().int().positive() })

export function assignOwnership(base: string, asset: Asset, project: string, signal: AbortSignal) {
  const body = JSON.stringify({ account: asset.account, region: asset.region, kind: asset.kind, asset_id: asset.id, target_project: project })
  return request(base + '/assets/ownership', { method: 'PATCH', match: asset.ownership_revision, body, signal }, receipt)
}
