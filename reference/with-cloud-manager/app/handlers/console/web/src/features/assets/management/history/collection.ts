import { z } from 'zod'
import { pageSchema } from '../../../../shared/api/page'
import { collectionReader } from '../../../../shared/collection/read-page'
import { createCollection } from '../../../../shared/collection/store'
import { request } from '../../../session/client'
import { takeoverHistoryStates, takeoverItemSchema } from '../takeover-api'

export const takeoverRecordSchema = takeoverItemSchema.extend({
  status: z.union([z.literal('pending'), takeoverHistoryStates]), reviewer: z.string().optional(), reviewed_at: z.string().optional(),
})

const historyItem = takeoverRecordSchema.extend({ status: takeoverHistoryStates })

export const managementTakeoverHistory = createCollection(collectionReader(
  request, '/management-takeovers/history', pageSchema(historyItem), 'cursor',
))
