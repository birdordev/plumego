import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const kind = z.enum(['generic', 'go', 'java', 'nodejs', 'php', 'python', 'dotnet'])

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
  action: z.enum(['deploy', 'rollback']),
})

export const projectReleaseTargets = z.record(hash, target)

const manifest = z.strictObject({
  target,
  intent_sha256: hash,
  previous_state: z.enum(['absent', 'active', 'inactive', 'failed']),
  previous_fragment_sha256: hash.optional(),
}).refine(({ target, previous_state, previous_fragment_sha256 }) => previous_state === 'absent'
  ? target.action === 'deploy' && previous_fragment_sha256 === undefined
  : !!previous_fragment_sha256 && previous_fragment_sha256 !== target.fragment_sha256)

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
