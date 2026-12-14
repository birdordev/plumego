import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { validRegistryAuthority } from '../delivery/registry-authority'

const label = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const authority = z.string().max(259).refine(validRegistryAuthority)
const runtime = z.enum(['docker', 'podman'])
const consumer = z.discriminatedUnion('kind', [
  z.strictObject({ kind: z.literal('engine'), runtime, name: label }),
  z.strictObject({ kind: z.literal('compose'), runtime, name: label, version: label }),
])

const registrySettings = z.strictObject({
  revision: z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER),
  paused: z.array(authority).max(32),
  profiles: z.array(z.strictObject({
    name: label.max(64), ready: z.boolean(), authority, consumers: z.array(consumer).max(32).optional(),
  })).max(16),
  status: z.enum(['pending', 'online', 'offline', 'revoked']),
  observed_at: time.optional(),
})

export type RegistrySettings = z.infer<typeof registrySettings>

export function readRegistrySettings(target: string, signal: AbortSignal) {
  return request(target, { signal }, registrySettings)
}

export function changeRegistrySettings(target: string, revision: number, registry: string, paused: boolean) {
  return request(target, { method: 'PUT', body: JSON.stringify({ revision, registry, paused }) }, registrySettings)
}

export function canonicalRegistryAuthority(value: string) {
  return value === 'index.docker.io' ? 'docker.io' : value
}
