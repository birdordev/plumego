import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'

const hash = z.string().regex(/^[a-f0-9]{64}$/)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/)
const plan = z.strictObject({
  kind: label,
  target: label,
  action: label,
  sha256: hash,
  resource: z.string().min(1).max(512).optional(),
  generation: hash.optional(),
  version: label.optional(),
  artifact_sha256: hash,
  baseline_sha256: hash.optional(),
}).refine(({ kind, resource, generation, baseline_sha256 }) => kind === 'workspace-text-edit'
  ? !!resource && !!generation && !!baseline_sha256
  : generation === undefined && (resource === undefined || label.safeParse(resource).success))

const input = z.strictObject({ id: label, plan })
const operation = z.object({
  id: label, plan, status: z.string(), requester: z.string(), approver: z.string().optional(), created_at: time,
  approved_until: time.optional(), claim_until: time.optional(),
  write_authorized_at: time.optional(), run_until: time.optional(),
  receipt: z.object({ sha256: hash, status: z.string(), state: z.string() }).optional(),
})
const page = z.object({ items: z.array(operation).max(50), next: label.optional() })

export type LocalPlan = z.infer<typeof input>
export type LocalOperation = z.infer<typeof operation>

export function parsePlan(raw: string): LocalPlan | undefined {
  try {
    const result = input.safeParse(JSON.parse(raw))
    return result.success && result.data.plan.kind !== 'workspace-text-edit' ? result.data : undefined
  } catch {
    return undefined
  }
}

export function readOperations(path: string, signal: AbortSignal) {
  return request(path, { signal }, page)
}

export function submitPlan(path: string, payload: LocalPlan) {
  return request(path, { method: 'POST', body: JSON.stringify(payload) }, operation)
}

export function reviewPlan(path: string, entry: LocalOperation, decision: 'approve' | 'cancel' | 'abandon') {
  return request(path + '/' + encodeURIComponent(entry.id) + '/review', {
    method: 'PUT', body: JSON.stringify({ sha256: entry.plan.sha256, action: decision }),
  }, operation)
}
