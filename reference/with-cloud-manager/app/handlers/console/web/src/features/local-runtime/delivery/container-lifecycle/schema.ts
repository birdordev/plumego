import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/u)
const sourceStatus = z.enum(['created', 'exited', 'running', 'paused'])

export const containerLifecycleAction = z.enum(['create', 'start', 'stop', 'restart', 'pause', 'resume', 'retire'])
export type ContainerLifecycleAction = z.infer<typeof containerLifecycleAction>

const allowedSources: Record<ContainerLifecycleAction, readonly z.infer<typeof sourceStatus>[]> = {
  create: [],
  start: ['created', 'exited'],
  stop: ['running'],
  restart: ['running'],
  pause: ['running'],
  resume: ['paused'],
  retire: [],
}

export const containerRestartPolicy = z.strictObject({
  name: z.enum(['no', 'on-failure', 'always', 'unless-stopped']),
  max_retries: z.number().int().min(0).max(100).optional(),
}).refine((policy) => policy.name === 'on-failure' || !policy.max_retries)

export const containerResourceLimits = z.strictObject({
  cpu_millis: z.number().int().min(100).max(32000).optional(),
  memory_mib: z.number().int().min(64).max(65536).optional(),
}).refine((limits) => limits.cpu_millis !== undefined || limits.memory_mib !== undefined)

const manifest = z.strictObject({
  runtime: z.enum(['docker', 'podman']), image_id: z.string().regex(/^sha256:[a-f0-9]{64}$/u),
  network_id: hash.optional(), dependencies_sha256: hash, container_id: hash.optional(),
  source_status: sourceStatus.optional(), restart_policy: containerRestartPolicy.optional(),
  limits: containerResourceLimits.optional(),
  volumes: z.array(z.strictObject({ name: label, destination: z.string().startsWith('/').max(150), read_only: z.boolean() })).max(8).optional(),
}).refine((target) => !target.limits || target.runtime === 'docker')

export function readContainerLifecycle(raw: string) {
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function validContainerLifecyclePlan(raw: string, action: string) {
  const container = readContainerLifecycle(raw)
  const parsed = containerLifecycleAction.safeParse(action)
  if (!container || !parsed.success) return false
  if (parsed.data === 'create') return !container.container_id && !container.source_status
  if (parsed.data === 'retire') return !!container.container_id && !container.source_status
  return !!container.container_id && !!container.source_status && allowedSources[parsed.data].includes(container.source_status)
}
