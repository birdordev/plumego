import { z } from 'zod'

const projectName = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/u)
const version = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u)
const releaseVersion = z.object({
  version,
  runtime: z.enum(['go', 'java', 'nodejs', 'php', 'python', 'dotnet', 'generic']),
  fragment_sha256: z.string().regex(/^[a-f0-9]{64}$/u),
})
export const projectObservation = z.object({
  name: projectName,
  state: z.enum(['running', 'stopped', 'degraded', 'unknown', 'undeployed', 'retired']),
  startup: z.enum(['enabled', 'disabled', 'unsupported']).optional(),
  current_version: version.optional(),
  log_revision: z.string().regex(/^[a-f0-9]{64}$/u).optional(),
  versions: z.array(releaseVersion).min(1).max(32),
})
export const projectSummary = z.object({ name: projectName, observation: projectObservation.optional() })
export type ProjectObservation = z.infer<typeof projectObservation>
