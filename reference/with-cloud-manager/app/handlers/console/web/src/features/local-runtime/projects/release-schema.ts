import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const kind = z.enum(['generic', 'go', 'java', 'nodejs', 'php', 'python', 'dotnet'])
export const projectResourceLimits = z.strictObject({
  memory_mib: z.number().int().min(16).max(1048576),
  cpu_milli: z.number().int().min(100).max(128000),
})

const projectName = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,50}[a-z0-9])?$/u)
const stopTimeoutSeconds = z.number().int().min(1).max(30)
const version = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u)

const artifactIntake = z.strictObject({
  workspace: z.string().min(1).max(96),
  directory: z.string().min(1).max(512),
})
export const projectArtifactUpload = z.strictObject({
  id: z.uuid(), workspace: z.string().min(1).max(96), generation: hash,
  path: z.string().min(1).max(512), sha256: hash, size: z.number().int().min(1).max(256 * 1024 * 1024),
})
export type ProjectArtifactIntake = z.infer<typeof artifactIntake>
export const projectRegistrationDraft = z.strictObject({
  name: projectName, version, limits: projectResourceLimits, upload: projectArtifactUpload.optional(), stop_timeout_seconds: stopTimeoutSeconds.optional(),
})
const registrationPolicy = z.strictObject({
  name_prefix: z.string().max(40).refine((prefix) => prefix.endsWith('-') && projectName.safeParse(prefix.slice(0, -1)).success),
  limits: projectResourceLimits,
  artifact_intake: artifactIntake.optional(), max_stop_timeout_seconds: stopTimeoutSeconds.optional(),
})

const descriptor = z.strictObject({
  name: projectName,
  version,
  generation: hash,
  runtime: kind,
  host_sha256: hash,
  artifact_sha256: hash,
  fragment_sha256: hash,
  memory_mib: z.number().int().min(16).max(1048576),
  cpu_milli: z.number().int().min(100).max(128000),
  readiness_probe: z.boolean(),
  versioned_readiness: z.literal(true).optional(), stop_timeout_seconds: stopTimeoutSeconds.optional(),
  editable_limits: projectResourceLimits.optional(),
})

const dataBackupPolicy = z.strictObject({ repository_sha256: hash, registry_sha256: hash, retired_sha256: hash })
const projectDataSnapshot = z.string().regex(/^project-data-[a-f0-9]{40}$/u)
export const projectDataBackupEvidence = z.strictObject({
  id: projectDataSnapshot, manifest_sha256: hash, payload_sha256: hash,
  bytes: z.number().int().positive().max(64 * 1024 ** 3),
})
const backupSource = z.strictObject({ operation: z.uuid(), snapshot: projectDataBackupEvidence })
const dataReclaim = z.strictObject({
  source: backupSource,
  plan: z.strictObject({
    project: projectName, host_sha256: hash, directory_sha256: hash, tree_sha256: hash,
    snapshot: projectDataBackupEvidence, policy: dataBackupPolicy, protect_until: z.iso.datetime(), sha256: hash,
  }),
})

const restoreBundle = z.string().regex(/^project-restore-[a-f0-9]{40}$/u)
const dataRestore = z.strictObject({
  source: backupSource,
  objectives: z.strictObject({ max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive() }).optional(),
  plan: z.strictObject({
    project: projectName, host_sha256: hash, policy: dataBackupPolicy, destination_sha256: hash,
    snapshot: projectDataBackupEvidence, snapshot_at: z.iso.datetime(), reference_at: z.iso.datetime(),
    bundle: restoreBundle, sha256: hash,
  }),
}).refine(({ plan }) => Date.parse(plan.reference_at) >= Date.parse(plan.snapshot_at))

export const projectDataRestoreEvidence = z.strictObject({
  operation_id: z.uuid(), plan_sha256: hash, bundle: restoreBundle, tree_sha256: hash,
  started_at: z.iso.datetime(), read_back_at: z.iso.datetime(),
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(),
})

const target = descriptor.extend({
  action: z.enum(['deploy', 'rollback', 'start', 'stop', 'restart', 'enable-at-boot', 'disable-at-boot', 'register', 'retire', 'reclaim', 'backup-data', 'reclaim-data', 'restore-data', 'seed-data']),
  registration: registrationPolicy.optional(),
  data_backup: dataBackupPolicy.optional(),
  restore_sha256: hash.optional(),
  seed_prefix: z.string().max(40).regex(/^[a-z0-9][a-z0-9-]*-$/u).optional(),
  seed_sha256: hash.optional(),
  reclaim: z.strictObject({
    protect_until: z.iso.datetime(), retired_sha256: hash, profiles_sha256: hash, versions: z.number().int().min(1).max(32),
  }).optional(),
}).refine((target) => (!target.versioned_readiness || target.readiness_probe) &&
  (target.action === 'register') === Boolean(target.registration) &&
  (!target.registration?.max_stop_timeout_seconds || (target.stop_timeout_seconds ?? 0) <= target.registration.max_stop_timeout_seconds) &&
  (target.action === 'reclaim') === Boolean(target.reclaim) &&
  (target.action === 'restore-data') === Boolean(target.restore_sha256) &&
  (target.action === 'seed-data') === Boolean(target.seed_sha256) && (target.action === 'seed-data') === Boolean(target.seed_prefix) &&
  (target.action === 'backup-data' || target.action === 'reclaim-data' || target.action === 'restore-data') === Boolean(target.data_backup))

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
  previous_state: z.enum(['absent', 'active', 'inactive', 'failed', 'retired']),
  previous_fragment_sha256: hash.optional(),
  previous_startup: z.enum(['enabled', 'disabled']).optional(),
  limit_edit: z.strictObject({ limits: projectResourceLimits, artifact_sha256: hash, fragment_sha256: hash }).optional(),
  registration: z.strictObject({ draft: projectRegistrationDraft, candidate: descriptor }).optional(),
  data_backup: z.strictObject({ tree_sha256: hash, snapshot: projectDataSnapshot }).optional(),
  data_reclaim: dataReclaim.optional(),
  data_restore: dataRestore.optional(),
  data_seed: z.strictObject({
    original: projectName, host_sha256: hash, project: projectName, policy_sha256: hash, sha256: hash,
    source: z.strictObject({ operation: z.uuid(), plan_sha256: hash, tree_sha256: hash }),
  }).optional(),
}).refine(({ target, intent_sha256, previous_state, previous_fragment_sha256, previous_startup, limit_edit, registration, data_backup, data_reclaim, data_restore, data_seed }) => {
  if ((target.action === 'backup-data') !== Boolean(data_backup)) return false
  if ((target.action === 'reclaim-data') !== Boolean(data_reclaim)) return false
  if ((target.action === 'restore-data') !== Boolean(data_restore)) return false
  if ((target.action === 'seed-data') !== Boolean(data_seed)) return false
  if (data_seed && (data_seed.original !== target.name || data_seed.project === target.name || data_seed.host_sha256 !== target.host_sha256 ||
    data_seed.policy_sha256 !== target.seed_sha256 || data_seed.sha256 !== intent_sha256 ||
    !target.seed_prefix || !data_seed.project.startsWith(target.seed_prefix))) return false
  if (data_restore && data_restore.plan.destination_sha256 !== target.restore_sha256) return false
  const fileOperation = data_reclaim ?? data_restore
  if (fileOperation) {
    const { source, plan } = fileOperation
    if (plan.project !== target.name || plan.host_sha256 !== target.host_sha256 || plan.sha256 !== intent_sha256 ||
      Object.keys(plan.policy).some((key) => plan.policy[key as keyof typeof plan.policy] !== target.data_backup?.[key as keyof typeof plan.policy]) ||
      Object.keys(plan.snapshot).some((key) => plan.snapshot[key as keyof typeof plan.snapshot] !== source.snapshot[key as keyof typeof plan.snapshot])) return false
  }
  if (target.action === 'register') {
    if (!registration || !target.registration) return false
    const { draft, candidate } = registration
    const intake = target.registration.artifact_intake
    if (intake) {
      if (!draft.upload || draft.upload.workspace !== intake.workspace ||
        draft.upload.path.split('/').slice(0, -1).join('/') !== intake.directory) return false
    } else if (draft.upload) return false
    return !limit_edit && !previous_fragment_sha256 && !previous_startup && previous_state === 'absent' &&
      draft.name.startsWith(target.registration.name_prefix) && draft.limits.cpu_milli <= target.registration.limits.cpu_milli &&
      draft.limits.memory_mib <= target.registration.limits.memory_mib && draft.name === candidate.name && draft.version === candidate.version &&
      draft.limits.cpu_milli === candidate.cpu_milli && draft.limits.memory_mib === candidate.memory_mib &&
      candidate.runtime === target.runtime && candidate.host_sha256 === target.host_sha256 &&
      candidate.readiness_probe === target.readiness_probe && candidate.versioned_readiness === target.versioned_readiness &&
      (draft.stop_timeout_seconds ?? 0) <= (target.registration.max_stop_timeout_seconds ?? 0) &&
      candidate.stop_timeout_seconds === (draft.stop_timeout_seconds ?? target.stop_timeout_seconds) && !candidate.editable_limits
  }
  if (registration) return false
  if (target.action === 'reclaim' || target.action === 'backup-data' || target.action === 'reclaim-data' || target.action === 'restore-data' || target.action === 'seed-data') {
    return !limit_edit && previous_state === 'retired' && !previous_startup && !previous_fragment_sha256
  }
  if (previous_state === 'retired') return false
  if (target.action === 'retire') {
    return !limit_edit && (previous_state === 'absent' && !previous_startup && !previous_fragment_sha256 ||
      previous_state === 'inactive' && previous_startup === 'disabled' && previous_fragment_sha256 === target.fragment_sha256)
  }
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
