import { z } from 'zod'
import { request } from '@/features/session/client'

const revision = z.string().regex(/^(0|[1-9][0-9]{0,18})$/)
export const editableModes = z.enum(['observe', 'platform', 'external'])
export const managementCoverages = z.enum(['power', 'lifecycle'])
const mode = z.union([z.literal('account'), editableModes])
const management = z.object({ mode, coverage: managementCoverages.default('power'), revision, ownership_revision: revision })

export type PowerMode = z.infer<typeof mode>
export type ManagementCoverage = z.infer<typeof managementCoverages>
export type PowerManagement = z.infer<typeof management>

export function readPowerManagement(target: string, signal: AbortSignal) {
  return request(target, { signal }, management)
}

export function setPowerManagement(target: string, previous: PowerManagement, input: { mode: z.infer<typeof editableModes>; coverage: ManagementCoverage }, signal: AbortSignal) {
  return request(target, { method: 'PUT', match: previous.revision, signal,
    body: JSON.stringify({ ...input, ownership_revision: previous.ownership_revision }),
  }, management)
}
