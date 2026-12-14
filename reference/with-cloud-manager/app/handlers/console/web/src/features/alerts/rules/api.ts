import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

export const ruleSourceLabel = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u
const label = z.string().regex(ruleSourceLabel)
const site = z.object({
  connector: label, site: label, format: z.enum(['nginx', 'caddy']), last_seen_at: time,
  configured: z.number().int().min(0).max(3), enabled: z.number().int().min(0).max(3),
}).refine((source) => source.enabled <= source.configured)
const page = z.object({ items: z.array(site).max(40), next: z.string().max(257).optional() })

export function listWebsiteRuleSources(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}
