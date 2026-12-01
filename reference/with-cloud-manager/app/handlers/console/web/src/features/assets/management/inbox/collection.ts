import { z } from 'zod'
import { pageSchema } from '../../../../shared/api/page'
import { collectionReader } from '../../../../shared/collection/read-page'
import { createCollection } from '../../../../shared/collection/store'
import { request } from '../../../session/client'
import { takeoverSchema } from '../takeover-api'

const pending = takeoverSchema.extend({
  status: z.literal('pending'), account: z.string(), region: z.string(), kind: z.string(), asset_id: z.string(),
  name: z.string(), requester: z.string(), created_at: z.string(),
})

export type PendingTakeover = z.infer<typeof pending>

export const managementTakeoverCollection = createCollection(collectionReader(
  request, '/management-takeovers', pageSchema(pending), 'cursor',
))
