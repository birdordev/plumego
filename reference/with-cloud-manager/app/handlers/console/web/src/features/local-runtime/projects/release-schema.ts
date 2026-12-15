import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const kind = z.enum(['generic', 'go', 'java', 'nodejs', 'php', 'python', 'dotnet'])
export const projectResourceLimits = z.strictObject({
  memory_mib: z.number().int().min(16).max(1048576),
  cpu_milli: z.number().int().min(100).max(128000),
})

const target = z.strictObject({
  name: z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,50}[a-z0-9])?$/u),
  version: z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u),
  generation: hash,
  runtime: kind,
  host_sha256: hash,
  artifact_sha256: hash,
  fragment_sha256: hash,
  memory_mib: z.number().int().min(16).max(1048576),
  cpu_milli: z.number().int().min(100).max(128000),
  readiness_probe: z.boolean(),
  editable_limits: projectResourceLimits.optional(),
  action: z.enum(['deploy', 'rollback', 'start', 'stop', 'restart', 'enable-at-boot', 'disable-at-boot']),
})

export const projectReleaseTargets = z.record(hash, target)
export type ProjectReleaseTarget = z.infer<typeof target>

export function projectServiceAction(action: string) {
  return action === 'start' || action === 'stop' || action === 'restart' || projectStartupAction(action)
}

export function projectStartupAction(action: string) {
  return action === 'enable-at-boot' || action === 'disable-at-boot'
}

const manifest = z.strictObject({
  target,
  intent_sha256: hash,
  previous_state: z.enum(['absent', 'active', 'inactive', 'failed']),
  previous_fragment_sha256: hash.optional(),
  previous_startup: z.enum(['enabled', 'disabled']).optional(),
  limit_edit: z.strictObject({ limits: projectResourceLimits, artifact_sha256: hash, fragment_sha256: hash }).optional(),
}).refine(({ target, previous_state, previous_fragment_sha256, previous_startup, limit_edit }) => {
  if (limit_edit && (target.action !== 'deploy' || !target.editable_limits ||
    limit_edit.limits.cpu_milli > target.editable_limits.cpu_milli ||
    limit_edit.limits.memory_mib > target.editable_limits.memory_mib)) return false
  if (projectStartupAction(target.action)) {
    return previous_state !== 'absent' && previous_fragment_sha256 === target.fragment_sha256 &&
      previous_startup === (target.action === 'enable-at-boot' ? 'disabled' : 'enabled')
  }
  if (previous_startup) return false
  if (projectServiceAction(target.action)) {
    return previous_fragment_sha256 === target.fragment_sha256 && (target.action === 'start'
      ? previous_state === 'inactive' || previous_state === 'failed' : previous_state === 'active')
  }
  return previous_state === 'absent' ? target.action === 'deploy' && previous_fragment_sha256 === undefined
    : !!previous_fragment_sha256 && previous_fragment_sha256 !== (limit_edit?.fragment_sha256 ?? target.fragment_sha256)
})

export type ProjectReleaseManifest = z.infer<typeof manifest>

export function readProjectReleaseManifest(raw: string | undefined) {
  if (!raw || raw.length > 4096) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
