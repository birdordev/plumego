import { z } from 'zod'
import { time } from '../../../shared/api/fields'
import { request } from '../../session/client'

const state = z.enum(['running', 'stopped'])
const drift = z.object({
  id: z.string(),
  name: z.string(),
  account: z.string(),
  region: z.string(),
  provider: z.string(),
  desired_state: state,
  observed_state: state,
  source: z.enum(['inventory_snapshot', 'operation_readback']),
  observed_at: time,
})
const page = z.object({ items: z.array(drift), next: z.string().optional() })

export type PowerDrift = z.infer<typeof drift>

export function readPowerDrift(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}
