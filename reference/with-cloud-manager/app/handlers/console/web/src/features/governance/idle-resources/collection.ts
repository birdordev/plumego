import { z } from 'zod'
import { assetId, time } from '../../../shared/api/fields'
import { pageSchema } from '../../../shared/api/page'
import { collectionReader } from '../../../shared/collection/read-page'
import { createCollection } from '../../../shared/collection/store'
import { request } from '../../session/client'

const idleResource = z.object({
  account: z.string(),
  provider: z.string(),
  region: z.string(),
  kind: z.enum(['volume', 'elastic-ip']),
  id: assetId,
  name: z.string(),
  observed_at: time,
  completed_at: time,
  size_gib: z.number().int().positive().optional(),
})

export type IdleResource = z.infer<typeof idleResource>
export const idleResourceCollection = createCollection(collectionReader(request, '/governance/idle-resources', pageSchema(idleResource), 'cursor'))
