import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'
import { readGatewayRetirement } from './gateway-retirement'
import { gatewayACMEEvidence, readGatewayACMEManifest, readGatewayCertificateManifest } from './gateway-certificate'
import { readNativeLNMPApproval } from './native-lnmp'
import { workspaceTransferLimit } from '../files/api'
import { pvcRecoveryEvidence, readPVCRecoveryPlan } from './pvcRecovery'
import { pitrEvidence, readMySQLPITRPlan, readPostgresPITRPlan } from './pitr'
import { keeperEvidence, readKeeperPlan } from './keeper'
import { cacheAOFRestoreEvidence, readCacheAOFRestorePlan } from './cacheAOFRestore'
import { clickHouseRestoreEvidence, readClickHouseRestorePlan } from './clickHouseRestore'
import { readComposeCatalogManifest } from './compose-catalog'
import { readFirewallPlan } from './firewall/schema'
import { readProjectReleaseManifest } from '../projects/release-schema'

const hash = z.string().regex(/^[a-f0-9]{64}$/)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/)
const archiveFiles = z.array(z.strictObject({ path: z.string().min(1).max(512), sha256: hash })).min(1).max(20)
const recoverySummary = z.strictObject({
  point_id: label, point_sha256: hash, failure_at: time,
  max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
  mode: z.literal('native-lnmp').optional(),
})
const recoveryEvidence = z.object({
  format_version: z.literal(1), operation_id: label, plan_sha256: hash, point_id: label, point_sha256: hash,
  target: label, target_version: label, database_restore_sha256: hash, file_sample_sha256: hash, row_sample_sha256: hash,
  recovery_point_at: time, failure_at: time, read_back_at: time,
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(),
  max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
})
const runtimeInstallPlan = z.strictObject({
  kind: z.enum(['go', 'java', 'nodejs', 'php', 'python', 'dotnet']),
  version: label, arch: z.enum(['amd64', 'arm64']), host_sha256: hash, archive_sha256: hash,
  archive_prefix: z.string().min(1).max(255).optional(),
  runtime_binary: z.string().regex(/^\/[a-zA-Z0-9._/-]+$/u).max(1024), plan_sha256: hash,
})
const runtimeEvidence = z.strictObject({ runtime_sha256: hash, tree_sha256: hash })
const containerLifecycle = z.strictObject({
  runtime: z.enum(['docker', 'podman']), image_id: z.string().regex(/^sha256:[a-f0-9]{64}$/u),
  network_id: hash.optional(), dependencies_sha256: hash, container_id: hash.optional(),
  volumes: z.array(z.strictObject({ name: label, destination: z.string().startsWith('/').max(150), read_only: z.boolean() })).max(8).optional(),
})

export function readContainerLifecycle(raw: string) {
  try {
    const result = containerLifecycle.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function readRuntimeInstallPlan(raw: string) {
  try {
    const result = runtimeInstallPlan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function readRecoverySummary(raw: string) {
  try {
    const result = recoverySummary.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function readArchiveManifest(raw: string) {
  try {
    const value = archiveFiles.safeParse(JSON.parse(raw))
    return value.success ? value.data : undefined
  } catch {
    return undefined
  }
}

export const localPlan = z.strictObject({
  kind: label,
  target: label,
  action: label,
  sha256: hash,
  resource: z.string().min(1).max(512).optional(),
  source: z.string().min(1).max(512).optional(),
  manifest: z.string().min(1).max(65536).optional(),
  generation: hash.optional(),
  origin: z.uuid().optional(),
  size: z.number().int().nonnegative().optional(),
  version: label.optional(),
  artifact_sha256: hash,
  baseline_sha256: hash.optional(),
}).refine(({ kind, resource, generation, baseline_sha256, origin, size, source, action, manifest, target, version, sha256, artifact_sha256 }) => {
  if (kind === 'workspace-archive') {
    const files = manifest && readArchiveManifest(manifest)
    return !!resource && !!generation && !baseline_sha256 && !origin && size === undefined && !source &&
      !!files && (action === 'archive' || action === 'extract' && files.length === 1)
  }
  if (kind === 'site-recovery-drill') return action === 'restore' && !!manifest && !!readRecoverySummary(manifest) &&
    !!baseline_sha256 && !resource && !generation && !origin && size === undefined && !source
  if (kind === 'site-pvc-recovery') {
    const pvc = readPVCRecoveryPlan(manifest)
    return !!pvc && action === 'restore' && pvc.name === target && pvc.new_directory === resource &&
      pvc.manifest_sha256 === artifact_sha256 && !version && !baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-postgres-pitr') {
    const pitr = readPostgresPITRPlan(manifest)
    return !!pitr && action === 'restore' && pitr.name === target && pitr.target === resource &&
      pitr.manifest_sha256 === artifact_sha256 && !version && !baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-mysql-pitr') {
    const pitr = readMySQLPITRPlan(manifest)
    return !!pitr && action === 'restore' && pitr.name === target && pitr.target === resource &&
      pitr.dump_sha256 === artifact_sha256 && !version && !baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-clickhouse-keeper') {
    const keeper = readKeeperPlan(manifest)
    return !!keeper && action === 'restore' && keeper.name === target && keeper.table === resource &&
      keeper.topology_sha256 === artifact_sha256 && !version && !baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-cache-aof-restore') {
    const recovery = readCacheAOFRestorePlan(manifest)
    return !!recovery && action === 'restore' && recovery.name === target && recovery.network === resource &&
      recovery.manifest_sha256 === artifact_sha256 && !version && !baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-clickhouse-restore') {
    const restore = readClickHouseRestorePlan(manifest)
    return !!restore && action === 'restore' && restore.name === target && restore.destination === resource &&
      restore.manifest_sha256 === artifact_sha256 && !version && !baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-project-runtime-install') {
    const runtime = manifest && readRuntimeInstallPlan(manifest)
    return !!runtime && action === 'install' && runtime.kind === target && runtime.version === version &&
      runtime.plan_sha256 === sha256 && runtime.archive_sha256 === artifact_sha256 &&
      !resource && !generation && !origin && !baseline_sha256 && size === undefined && !source
  }
  if (kind === 'site-container-lifecycle') {
    const container = manifest && readContainerLifecycle(manifest)
    return !!container && (action === 'create' && !container.container_id || action === 'retire' && !!container.container_id) &&
      label.safeParse(resource).success && !!version && !!baseline_sha256 && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-native-lnmp-release') {
    const native = readNativeLNMPApproval(manifest)
    return !!native && !!version && native.current_version !== version && !!baseline_sha256 &&
      (action === 'deploy' || action === 'rollback' && native.mode !== 'install') &&
      native.candidate_sha256 === artifact_sha256 && !resource && !generation && !source && !origin && size === undefined
  }
  if (kind === 'site-gateway' && action === 'retire' && manifest) {
    return !!readGatewayRetirement(manifest) && !!version && !!baseline_sha256 &&
      !resource && !generation && !source && !origin && size === undefined
  }
  if (kind === 'site-certificate-bind') {
    const certificate = action === 'automate' ? readGatewayACMEManifest(manifest) : action === 'bind' ? readGatewayCertificateManifest(manifest) : undefined
    return !!certificate && certificate.domain === resource && !!version && !!baseline_sha256 &&
      !generation && !source && !origin && size === undefined
  }
  if (kind === 'compose' && manifest) {
    const site = readComposeCatalogManifest(manifest)
    return !!site && site.target.project === target && site.target.version === version && site.target.action === action &&
      !!baseline_sha256 && (site.target.runtime === 'podman' || site.resolved.config_sha256 === artifact_sha256) &&
      !resource && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-firewall' && manifest) {
    const firewall = readFirewallPlan(manifest)
    return !!firewall && firewall.target.name === target && firewall.target.version === version && action === 'apply' &&
      !!baseline_sha256 && !resource && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-project-release' && manifest) {
    const release = readProjectReleaseManifest(manifest)
    return !!release && release.target.name === target && release.target.version === version && release.target.action === action &&
      release.target.artifact_sha256 === artifact_sha256 && !!baseline_sha256 && !resource && !generation && !origin && size === undefined && !source
  }
  if (manifest !== undefined) return false
  if (kind === 'workspace-copy' || kind === 'workspace-move') return !!resource && !!generation && !!source && source !== resource &&
    !baseline_sha256 && !origin && size === undefined
  if (source !== undefined) return false
  if (kind === 'workspace-blob-upload') return !!resource && !!generation && !baseline_sha256 && !origin && (size ?? 0) <= workspaceTransferLimit
  if (size !== undefined) return false
  if (kind === 'workspace-text-edit') return !!resource && !!generation && !!baseline_sha256 && !origin
  if (kind === 'workspace-recycle') return !!resource && !!generation && !!origin && !baseline_sha256
  return !origin && generation === undefined && (resource === undefined || label.safeParse(resource).success)
})

const input = z.strictObject({ id: label, plan: localPlan })
export const localOperation = z.object({
  id: label, plan: localPlan, status: z.string(), requester: z.string(), approver: z.string().optional(), created_at: time,
  approved_until: time.optional(), claim_until: time.optional(),
  write_authorized_at: time.optional(), run_until: time.optional(),
  receipt: z.object({ sha256: hash, status: z.string(), state: z.string(), recovery: recoveryEvidence.optional(),
    certificate_acme: gatewayACMEEvidence.optional(),
    runtime: runtimeEvidence.optional(), container: z.object({ container_id: hash }).optional(),
    pvc_recovery: pvcRecoveryEvidence.optional(), postgres_pitr: pitrEvidence.optional(), mysql_pitr: pitrEvidence.optional(),
    clickhouse_keeper: keeperEvidence.optional(), clickhouse_restore: clickHouseRestoreEvidence.optional(),
    cache_aof_restore: cacheAOFRestoreEvidence.optional() }).optional(),
})
export const localOperationPage = z.object({ items: z.array(localOperation).max(50), next: label.optional() })

export type LocalPlan = z.infer<typeof input>
export type LocalOperation = z.infer<typeof localOperation>
export type SiteRecoveryEvidence = z.infer<typeof recoveryEvidence>
export type WorkspaceRecycleItem = { id: string; path: string; sha256: string; origin?: string }
export type WorkspaceRecycleBatch = {
  workspace: string; generation: string; action: 'trash' | 'restore'; items: WorkspaceRecycleItem[]
}

export type WorkspaceCopyBatch = {
  workspace: string; generation: string; items: { id: string; source: string; target: string; sha256: string }[]
}

export function parsePlan(raw: string): LocalPlan | undefined {
  try {
    const result = input.safeParse(JSON.parse(raw))
    if (!result.success) return undefined
    const plan = result.data.plan
    if (plan.kind === 'site-certificate-bind') {
      const certificate = plan.action === 'automate' ? readGatewayACMEManifest(plan.manifest) : readGatewayCertificateManifest(plan.manifest)
      if (certificate?.catalog_generation) return undefined
    }
    if (plan.kind === 'site-cache-aof-restore' && readCacheAOFRestorePlan(plan.manifest)?.catalog_generation) return undefined
    return ['workspace-text-edit', 'workspace-recycle', 'workspace-blob-upload', 'workspace-copy', 'workspace-move', 'workspace-archive'].includes(plan.kind) ? undefined : result.data
  } catch {
    return undefined
  }
}

export function readOperations(path: string, signal: AbortSignal) {
  return request(path, { signal }, localOperationPage)
}

export function submitWorkspaceRecycle(path: string, payload: WorkspaceRecycleBatch, signal?: AbortSignal) {
  return request(path + '/recycle', { method: 'POST', body: JSON.stringify(payload), signal }, localOperationPage)
}

export function submitWorkspaceTransfer(path: string, action: 'copy' | 'move', payload: WorkspaceCopyBatch, signal?: AbortSignal) {
  return request(path + '/' + action, { method: 'POST', body: JSON.stringify(payload), signal }, localOperationPage)
}

export type WorkspaceArchiveInput = {
  id: string; workspace: string; generation: string; action: 'archive' | 'extract'; target: string; files: z.infer<typeof archiveFiles>
}

export function submitWorkspaceArchive(path: string, payload: WorkspaceArchiveInput, signal: AbortSignal) {
  return request(path + '/archive', { method: 'POST', body: JSON.stringify(payload), signal }, localOperation)
}

export function submitPlan(path: string, payload: LocalPlan) {
  return request(path, { method: 'POST', body: JSON.stringify(payload) }, localOperation)
}

export function reviewPlan(path: string, entry: LocalOperation, decision: 'approve' | 'cancel' | 'abandon') {
  return request(path + '/' + encodeURIComponent(entry.id) + '/review', {
    method: 'PUT', body: JSON.stringify({ sha256: entry.plan.sha256, action: decision }),
  }, localOperation)
}
