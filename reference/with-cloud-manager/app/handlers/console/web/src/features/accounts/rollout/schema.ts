import { z } from 'zod'

export const maxRolloutRules = 128
export const rolloutValueLength = 64
export const rolloutPeerAccountLength = 128
const regionCode = z.string().regex(/^[a-z0-9][a-z0-9-]{0,63}$/)

export const rolloutRule = z.object({
  region: regionCode,
  action: z.string().regex(/^[a-z][a-z0-9-]{0,63}$/),
  copy_direction: z.enum(['source', 'destination']).optional(),
  peer_account: z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/).optional(),
  peer_region: regionCode.optional(),
}).refine(({ region, action, copy_direction, peer_account, peer_region }) => {
  if (!copy_direction && !peer_account && !peer_region) return true
  return action === 'copy-image' && Boolean(copy_direction && peer_account && peer_region && region !== peer_region)
})

export const rolloutPolicy = z.object({
  revision: z.string().regex(/^(0|[1-9][0-9]{0,18})$/),
  rules: z.array(rolloutRule).max(maxRolloutRules),
})

export type RolloutRule = z.infer<typeof rolloutRule>
export type RolloutPolicy = z.infer<typeof rolloutPolicy>

export function rolloutRuleKey({ region, action, copy_direction, peer_account, peer_region }: RolloutRule) {
  return [region, action, copy_direction, peer_account, peer_region].join('/')
}

export function rolloutRulesConflict(a: RolloutRule, b: RolloutRule) {
  return a.region === b.region && a.action === b.action &&
    (!a.copy_direction || !b.copy_direction || rolloutRuleKey(a) === rolloutRuleKey(b))
}
