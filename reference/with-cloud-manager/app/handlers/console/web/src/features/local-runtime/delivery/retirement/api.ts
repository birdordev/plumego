import { z } from 'zod'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { time } from '@/shared/api/fields'
import { readGatewayRetirement } from '../gateway-retirement'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().min(1).max(128)
const target = z.strictObject({
  name, version: name, generation: digest, application: name, release: name,
  domains: z.array(z.string().min(1).max(253)).min(1).max(24),
  reclaim_runtime: z.boolean(),
  min_protect_until: time.optional(),
  recovery_points: z.array(z.strictObject({ id: name, sha256: digest, window_end: time })).min(1).max(16),
})
const catalog = z.record(z.string().max(257), target)
export type RetirementCatalog = z.infer<typeof catalog>

export const retirementAPI = defineConnectorPreflight('retirement', catalog, (plan) =>
  plan.kind === 'site-gateway' && plan.action === 'retire' &&
    Boolean(readGatewayRetirement(plan.manifest)?.catalog_generation))
