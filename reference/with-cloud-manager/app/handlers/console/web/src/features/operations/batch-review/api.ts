import { z } from 'zod'
import { submitProjectAdmission, type OperationAttempt } from '../forms/admission'
import type { Operation } from '../schema'
import { request } from '@/features/session/client'

export const maxReviewItems = 25
const commands = new Set(['start', 'stop', 'reboot', 'delete', 'attach-volume', 'detach-volume'])
const suffix = '/operation-approval-batches'
const receiptPath = suffix + '/by-idempotency-key'
export const reviewKey = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$/)
export const decisionSchema = z.enum(['approve', 'reject'])
export type ReviewDecision = z.infer<typeof decisionSchema>

const receiptSchema = z.object({
  id: z.string().min(1), decision: decisionSchema,
  items: z.array(z.object({ id: z.string().min(1), status: z.enum(['queued', 'failed']) })).min(1).max(maxReviewItems),
}).refine(({ decision, items }) => items.every(({ status }) => status === (decision === 'approve' ? 'queued' : 'failed')) &&
  new Set(items.map(({ id }) => id)).size === items.length)

export type ReviewReceipt = z.infer<typeof receiptSchema>

export function canSelectForReview(item: Operation) {
  return item.status === 'awaiting_approval' && item.resource_kind === 'instance' && commands.has(item.action) && !!item.account && !!item.region
}

export function prepareReview(base: string, items: readonly Operation[], decision: ReviewDecision): OperationAttempt {
  const body = JSON.stringify({ decision, items: items.map(({ id, updated_at, created_at }) => ({ id, observed_at: updated_at ?? created_at })) })
  return { target: base + suffix, body, key: crypto.randomUUID(), running: false, uncertain: false }
}

export function submitReview(base: string, attempt: OperationAttempt, items: readonly Operation[], decision: ReviewDecision) {
  const expected = receiptSchema.refine((value) => value.decision === decision && value.items.length === items.length &&
    value.items.every(({ id }, index) => id === items[index].id))
  return submitProjectAdmission(base, attempt, base + receiptPath, expected)
}

export function lookupReview(base: string, key: string, signal: AbortSignal) {
  return request(base + receiptPath, { key, signal }, receiptSchema)
}
