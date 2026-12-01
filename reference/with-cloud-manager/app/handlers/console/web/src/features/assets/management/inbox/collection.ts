import { z } from 'zod'
import { pageSchema } from '../../../../shared/api/page'
import { collectionReader } from '../../../../shared/collection/read-page'
import { createCollection } from '../../../../shared/collection/store'
import { request } from '../../../session/client'
import { takeoverItemSchema } from '../takeover-api'

const pending = takeoverItemSchema.extend({ status: z.literal('pending') })

export type PendingTakeover = z.infer<typeof pending>

export const managementTakeoverCollection = createCollection(collectionReader(
  request, '/management-takeovers', pageSchema(pending), 'cursor',
))
