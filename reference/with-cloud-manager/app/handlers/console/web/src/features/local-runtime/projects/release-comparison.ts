import type { LocalOperation } from '../delivery/api'
import { readProjectReleaseManifest } from './release-schema'

export function successfulRelease(entry: LocalOperation, project: string) {
  const { plan, receipt } = entry
  if (plan.target !== project || plan.kind !== 'site-project-release' ||
    !['deploy', 'rollback'].includes(plan.action) || entry.status !== 'succeeded' || receipt?.status !== 'succeeded' ||
    receipt.state !== 'running' || receipt.sha256 !== plan.sha256) return
  const release = readProjectReleaseManifest(plan.manifest)
  if (!release || release.target.action !== plan.action || release.target.name !== project || release.target.version !== plan.version) return
  const { target, limit_edit } = release
  const fragment = limit_edit?.fragment_sha256 ?? target.fragment_sha256
  const artifact = limit_edit?.artifact_sha256 ?? target.artifact_sha256
  if (artifact !== plan.artifact_sha256) return
  const limits = limit_edit?.limits ?? target
  return {
    id: entry.id, target, fragment, artifact,
    values: {
      version: target.version,
      host: target.host_sha256,
      runtime: target.runtime,
      artifact, fragment,
      cpu: limits.cpu_milli,
      memory: limits.memory_mib,
      timeout: target.stop_timeout_seconds,
      readiness: target.versioned_readiness ? 'versioned' : target.readiness_probe ? 'http' : 'process',
    },
  } as const
}

export type SuccessfulRelease = NonNullable<ReturnType<typeof successfulRelease>>
export type ReleaseField = keyof SuccessfulRelease['values']

export function releaseDifferences(base: SuccessfulRelease, candidate: SuccessfulRelease) {
  if (base.id === candidate.id || base.target.name !== candidate.target.name) return
  const fields = Object.keys(base.values) as ReleaseField[]
  return fields.filter((key) => base.values[key] !== candidate.values[key])
}
