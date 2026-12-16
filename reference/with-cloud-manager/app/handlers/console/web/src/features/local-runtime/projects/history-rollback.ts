import type { LocalOperation } from '../delivery/api'
import { successfulRelease } from './release-comparison'
import { readProjectReleaseManifest, type ProjectReleaseTarget } from './release-schema'
import type { ProjectObservation } from './schema'

export type HistoryRollback = {
  operation: string
  name: string
  version: string
  host: string
  runtime: ProjectReleaseTarget['runtime']
  artifact: string
  fragment: string
  current: string
}

export function historyRollback(entry: LocalOperation, project: string, observation?: ProjectObservation): HistoryRollback | undefined {
  if (!observation || observation.name !== project || observation.state === 'retired' || !observation.current_version ||
    observation.current_version === entry.plan.version) return
  const release = successfulRelease(entry, project)
  if (!release) return
  const { target, fragment, artifact } = release
  const current = observation.versions.find((item) => item.version === observation.current_version)
  if (!current || current.fragment_sha256 === fragment ||
    !observation.versions.some((item) => item.version === target.version && item.runtime === target.runtime && item.fragment_sha256 === fragment)) return
  return { operation: entry.id, name: project, version: target.version, host: target.host_sha256, runtime: target.runtime,
    artifact, fragment, current: current.fragment_sha256 }
}

export function matchesRollback(ref: HistoryRollback, target: ProjectReleaseTarget) {
  return target.action === 'rollback' && target.name === ref.name && target.version === ref.version &&
    target.runtime === ref.runtime && target.host_sha256 === ref.host && target.artifact_sha256 === ref.artifact &&
    target.fragment_sha256 === ref.fragment
}

export function matchesRollbackPlan(ref: HistoryRollback, plan: LocalOperation['plan']) {
  const release = readProjectReleaseManifest(plan.manifest)
  return !!release && matchesRollback(ref, release.target) && release.previous_fragment_sha256 === ref.current &&
    plan.kind === 'site-project-release' && plan.target === ref.name && plan.version === ref.version &&
    plan.action === 'rollback' && plan.artifact_sha256 === ref.artifact
}
