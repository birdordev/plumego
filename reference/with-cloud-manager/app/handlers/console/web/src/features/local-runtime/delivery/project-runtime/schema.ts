import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/)
const runtimeInstallFields = {
  kind: z.enum(['go', 'java', 'nodejs', 'php', 'python', 'dotnet']),
  version: z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/),
  arch: z.enum(['amd64', 'arm64']),
  host_sha256: hash,
  archive_sha256: hash,
  archive_prefix: z.string().min(1).max(255).optional(),
  runtime_binary: z.string().regex(/^\/[a-zA-Z0-9._/-]+$/u).max(1024),
  plan_sha256: hash,
}

const runtimeInstallPlan = z.strictObject(runtimeInstallFields)
const runtimeInstallPreview = z.strictObject({
  intent: runtimeInstallPlan, previous_state: z.enum(['absent', 'installed']),
})

export const runtimeTargets = z.record(hash, z.strictObject({
  ...runtimeInstallFields, generation: hash,
}).refine((target) => target.generation === target.plan_sha256))

export const runtimeEvidence = z.strictObject({ runtime_sha256: hash, tree_sha256: hash })

export function readRuntimeInstallPlan(raw?: string, generation?: string): z.infer<typeof runtimeInstallPreview> | {
  intent: z.infer<typeof runtimeInstallPlan>, previous_state?: undefined
} | undefined {
  if (!raw) return undefined
  try {
    const value: unknown = JSON.parse(raw)
    if (generation) {
      const result = runtimeInstallPreview.safeParse(value)
      return result.success && result.data.intent.plan_sha256 === generation ? result.data : undefined
    }
    const result = runtimeInstallPlan.safeParse(value)
    return result.success ? { intent: result.data } : undefined
  } catch {
    return undefined
  }
}
