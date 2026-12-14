import { z } from 'zod'
import { validRegistryAuthority } from '../registry-authority'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const label = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const image = z.string().regex(/^[a-z0-9][a-z0-9_.:/-]{0,190}@sha256:[a-f0-9]{64}$/u)
const engineBaseline = z.strictObject({
  reference: z.string().min(1).max(264),
  identity: digest.optional(),
  internal: z.boolean().optional(),
  registry: z.string().min(1).max(259).optional(),
})

export function readEngineResourceBaseline(raw: string | undefined) {
  if (!raw || raw.length > 512) return undefined
  try {
    return engineBaseline.safeParse(JSON.parse(raw)).data
  } catch {
    return undefined
  }
}

export function validEngineResourceBaseline(raw: string | undefined, action: string, requireRegistry: boolean) {
  const state = readEngineResourceBaseline(raw)
  if (!state || Boolean(state.identity) !== action.startsWith('remove-')) return false
  if (requireRegistry && !state.registry) return false
  if (state.registry && (action !== 'pull-image' || !validRegistryAuthority(state.registry) ||
    !state.reference.startsWith(state.registry + '/'))) return false
  switch (action) {
    case 'pull-image': case 'remove-image':
      return !state.internal && state.reference.includes('/') && image.safeParse(state.reference).success
    case 'create-network': case 'remove-network':
      return label.safeParse(state.reference).success
    case 'create-volume': case 'remove-volume':
      return !state.internal && label.safeParse(state.reference).success
    default:
      return false
  }
}
