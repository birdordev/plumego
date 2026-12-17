import { acceptsReleaseReceipt } from './native-lnmp/release-receipt'
import { z } from 'zod'
import { time } from '@/shared/api/fields'
import { request } from '@/features/session/client'
import { readGatewayReleasePlan } from './gateway-release/schema'
import { readGatewayRetirement } from './gateway-retirement'
import { gatewayACMEEvidence, gatewaySelfSignedEvidence, readGatewayACMEManifest, readGatewayCertificateManifest, readGatewaySelfSignedManifest } from './gateway-certificate'
import { nativeLNMPProvisionEvidence, readNativeLNMPProvisionPlan } from './native-lnmp/provision-schema'
import { nativeLNMPDatabaseEvidence, readNativeLNMPDatabasePlan } from './native-lnmp/database-schema'
import { readNativeLNMPPackagePlan } from './native-lnmp/package-schema'
import { nativeLNMPReleaseEvidence, readNativeLNMPApproval } from './native-lnmp'
import { workspaceArchiveInputLimit, workspaceArchiveTreeLimit, workspaceTransferLimit, workspaceUploadLimit } from '../files/api'
import { pvcRecoveryEvidence, readPVCRecoveryPlan } from './pvcRecovery'
import { pitrEvidence, readMySQLPITRPlan, readPostgresPITRPlan } from './pitr'
import { keeperEvidence, readKeeperPlan } from './keeper'
import { cacheAOFRestoreEvidence, readCacheAOFRestorePlan } from './cacheAOFRestore'
import { clickHouseRestoreEvidence, readClickHouseRestorePlan } from './clickHouseRestore'
import { composeDeploymentEvidence } from './compose/deployment-evidence'
import { sameComposeUninstall } from './compose/uninstall'
import { readComposeCatalogManifest, readComposeVolumeCatalogManifest } from './compose-catalog'
import { readFirewallPlan } from './firewall/schema'
import { readQuarantineManifest, validQuarantinePath } from './quarantine/schema'
import { projectDataBackupEvidence, projectDataRestoreEvidence, readProjectReleaseManifest } from '../projects/release-schema'
import { workspaceArchiveFormat } from './workspace-archive-format'
import { readRuntimeInstallPlan, runtimeEvidence } from './project-runtime/schema'
import { validContainerLifecyclePlan } from './container-lifecycle/schema'
import { validEngineResourceBaseline } from './engine-resources/schema'

import { isLVMGrowth, isLVMMembership, isPartitionGrowth, readLVMMembership, readMountGrowth } from './mount-growth'
import { isVolumeGroupAction, readCrossPoolRestoreManifest, readThinPoolCreateManifest, readThinPoolGrowthManifest, readThinPoolRetireManifest, readThinSnapshotManifest, readThinSnapshotRetireManifest, readThinVolumeManifest, readVolumeGroupManifest } from './volume-group'

const hash = z.string().regex(/^[a-f0-9]{64}$/)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/)
const nativeReclaimCancellation = z.strictObject({
  state: z.literal('cancelled'),
  site: label,
  recovery_point: label,
  approval_sha256: hash,
  recovery_sha256: hash,
  tree_sha256: hash,
  not_before: time,
})
const archiveFiles = z.array(z.strictObject({ path: z.string().min(1).max(512), sha256: hash,
  size: z.number().int().nonnegative().max(workspaceArchiveInputLimit).optional() })).min(1).max(20).refine((files) => {
  const sized = files[0]?.size !== undefined
  return files.every((file) => (file.size !== undefined) === sized) &&
    files.reduce((total, file) => total + (file.size ?? 0), 0) <= workspaceArchiveTreeLimit
})
export function validWorkspaceArchiveFiles(files: unknown) {
  return archiveFiles.safeParse(files).success
}
export const recoverySummary = z.strictObject({
  point_id: label, point_sha256: hash, failure_at: time,
  max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
  mode: z.literal('native-lnmp').optional(),
  catalog_generation: hash.optional(),
  protect_until: time.optional(),
})
const recoveryEvidence = z.object({
  format_version: z.union([z.literal(1), z.literal(2)]), tree_sha256: hash.optional(), operation_id: label, plan_sha256: hash, point_id: label, point_sha256: hash,
  target: label, target_version: label, database_restore_sha256: hash, file_sample_sha256: hash, row_sample_sha256: hash,
  recovery_point_at: time, failure_at: time, read_back_at: time,
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(),
  max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
}).refine((report) => (report.format_version === 2) === (report.tree_sha256 !== undefined))
export function readRecoverySummary(raw?: string) {
  if (!raw || raw.length > 1024) return undefined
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

const postgresOID = z.number().int().min(1).max(4_294_967_295)
const postgresMembershipBinding = z.strictObject({ role_oid: postgresOID, member_oid: postgresOID, grantor_oid: postgresOID })
const postgresACLName = z.string().min(1).refine((name) => new TextEncoder().encode(name).length <= 63 && !name.includes('\0'))
const postgresDatabaseACLBinding = z.strictObject({
  privilege: z.string(), database_oid: postgresOID,
  owner_oid: postgresOID, role_oid: postgresOID, grantor_oid: postgresOID,
  object_kind: z.enum(['schema', 'table', 'sequence']).optional(), schema: postgresACLName.optional(), object: postgresACLName.optional(),
  schema_oid: postgresOID.optional(), object_oid: postgresOID.optional(),
}).refine(({ owner_oid, role_oid, grantor_oid, privilege, object_kind, schema, object, schema_oid, object_oid }) => {
  if (new Set([owner_oid, role_oid, grantor_oid]).size !== 3) return false
  if (!object_kind) return !schema && !object && !schema_oid && !object_oid && ['CONNECT', 'CREATE', 'TEMPORARY'].includes(privilege)
  if (!schema || schema.startsWith('pg_') || ['information_schema', 'plumego_database_ops', 'plumego_role_ops'].includes(schema) || !schema_oid || !object_oid) return false
  if (object_kind === 'schema') return !object && schema_oid === object_oid && ['USAGE', 'CREATE'].includes(privilege)
  if (!object) return false
  return object_kind === 'table'
    ? ['SELECT', 'INSERT', 'UPDATE', 'DELETE', 'TRUNCATE', 'REFERENCES', 'TRIGGER', 'MAINTAIN'].includes(privilege)
    : ['USAGE', 'SELECT', 'UPDATE'].includes(privilege)
})

export function readPostgresDatabaseACLBinding(manifest?: string) {
  if (!manifest) return
  try {
    const binding = postgresDatabaseACLBinding.safeParse(JSON.parse(manifest))
    if (binding.success) return binding.data
  } catch {
    return
  }
}

export function readPostgresMembershipBinding(manifest?: string) {
  if (!manifest) return
  try {
    const binding = postgresMembershipBinding.safeParse(JSON.parse(manifest))
    if (binding.success) return binding.data
  } catch {
    return
  }
}

const mysqlACLBinding = z.strictObject({
  database: z.string().regex(/^[a-z][a-z0-9_]{0,63}$/u),
  user: z.string().regex(/^[a-z][a-z0-9_]{0,31}$/u),
  host: z.string().regex(/^[a-z0-9%.:_-]{1,255}$/u),
  privilege: z.enum(['SELECT', 'INSERT', 'UPDATE', 'DELETE', 'CREATE', 'DROP', 'REFERENCES', 'INDEX',
    'ALTER', 'CREATE VIEW', 'SHOW VIEW', 'TRIGGER', 'EXECUTE', 'ALTER ROUTINE']),
  object_kind: z.enum(['table', 'column', 'function', 'procedure']).optional(),
  object: z.string().min(1).max(128).optional(),
  column: z.string().min(1).max(128).optional(),
  before: z.number().int().nonnegative().max(2 ** 18 - 1),
}).refine((binding) => binding.object_kind
  ? !!binding.object && (binding.object_kind === 'column') === !!binding.column
  : !binding.object && !binding.column && ['SELECT', 'INSERT', 'UPDATE', 'DELETE'].includes(binding.privilege))

export function readMySQLACLBinding(manifest?: string) {
  if (!manifest) return
  try {
    const binding = mysqlACLBinding.safeParse(JSON.parse(manifest))
    if (binding.success) return binding.data
  } catch {
    return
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
  if (kind === 'site-kiri') {
    const timed = ['terminal', 'logs', 'files', 'files-write', 'share', 'preview', 'machine-lease'].includes(action)
    const preview = action === 'preview' || action === 'share'
    const distro = action === 'machine-create' || action === 'machine-lease'
    const known = timed || ['machine-create', 'machine-start', 'machine-stop', 'machine-delete', 'k3s-start', 'k3s-stop', 'k3s-delete'].includes(action)
    return known && !!version && !!baseline_sha256 && label.safeParse(resource).success && !generation && !origin &&
      (timed ? !!size && size >= 10 && size <= 3600 : size === undefined) &&
      (timed && action !== 'machine-lease' ? !!manifest && /^[1-9][0-9]{3,4}$/u.test(manifest) &&
        Number(manifest) >= 1024 && Number(manifest) <= 65535 : !manifest) &&
      (preview ? !!source && /^[0-9a-f]{40}$/u.test(source) : distro ? label.safeParse(source).success : !source)
  }
  if (kind === 'site-postgres-database-acl') {
    return ['grant-database-privilege', 'revoke-database-privilege'].includes(action) && postgresACLName.safeParse(resource).success &&
      !!source && /^[a-z][a-z0-9_]{0,62}$/u.test(source) && !source.startsWith('pg_') && source !== 'public' &&
      !!generation && generation === artifact_sha256 && !!readPostgresDatabaseACLBinding(manifest) &&
      !baseline_sha256 && size === undefined && !origin && !version
  }
  if (kind === 'site-postgres-membership') {
    const role = /^[a-z][a-z0-9_]{0,62}$/u
    return ['grant-membership', 'revoke-membership'].includes(action) && !!resource && !!source && resource !== source &&
      role.test(resource) && role.test(source) && !!generation && generation === artifact_sha256 &&
      !!readPostgresMembershipBinding(manifest) && !baseline_sha256 && size === undefined && !origin && !version
  }
  if (kind === 'site-mysql-database-acl') {
    const binding = readMySQLACLBinding(manifest)
    return !!binding && binding.database === resource && source === binding.user + '@' + binding.host &&
      ['grant-database-privilege', 'revoke-database-privilege'].includes(action) &&
      !!generation && generation === artifact_sha256 && !baseline_sha256 && size === undefined && !origin && !version
  }
  if (kind === 'site-mysql-database') {
    return action === 'create-database' && !!resource && /^[a-z][a-z0-9_]{0,63}$/u.test(resource) &&
      !['mysql', 'sys', 'information_schema', 'performance_schema', 'ndbinfo', 'plumego_privilege_inventory'].includes(resource) &&
      !!source && /^utf8mb4_[a-z0-9_]{1,56}$/u.test(source) && !!generation && generation === artifact_sha256 &&
      !baseline_sha256 && size === undefined && !origin && !manifest && !version
  }
  if (kind === 'site-postgres-role') {
    return action === 'create-role' && !!resource && /^[a-z][a-z0-9_]{0,62}$/u.test(resource) &&
      !resource.startsWith('pg_') && resource !== 'public' && !!generation && generation === artifact_sha256 &&
      !baseline_sha256 && size === undefined && !origin && !manifest && !source && !version
  }
  if (kind === 'site-process') {
    return action === 'terminate' && !!resource && /^linux-host:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/u.test(resource) &&
      /^[A-Za-z0-9_][A-Za-z0-9_.@+-]{0,14}$/u.test(target) && !!version && /^[1-9][0-9]{0,9}$/u.test(version) &&
      Number(version) > 1 && Number(version) <= 2 ** 31 - 1 && !!generation && size !== undefined && size > 0 &&
      !origin && !source && !manifest && !baseline_sha256
  }
  if (kind === 'site-mount') {
    if (!resource || !/^linux-host:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/u.test(resource) ||
      !baseline_sha256 || !generation || origin || size !== undefined) return false
    if (action === 'retire-thin-pool') return version === 'lvm2' && !source && !!readThinPoolRetireManifest(manifest)
    if (action === 'create-thin-pool') return version === 'lvm2' && !source && !!readThinPoolCreateManifest(manifest)
    if (action === 'grow-thin-pool') return version === 'lvm2' && !source && !!readThinPoolGrowthManifest(manifest)
    if (action === 'restore-thin-cross-pool') {
      const restore = readCrossPoolRestoreManifest(manifest)
      return version === 'lvm2' && !source && !!restore && restore.source_group !== target
    }
    if (action === 'retire-thin-snapshot') return version === 'lvm2' && !source && !!readThinSnapshotRetireManifest(manifest)
    if (action === 'create-thin-snapshot' || action === 'restore-thin-snapshot') {
      const snapshot = readThinSnapshotManifest(manifest)
      return version === 'lvm2' && !source && !!snapshot && Boolean(snapshot.restore) === (action === 'restore-thin-snapshot')
    }
    if (action === 'create-thin-volume') return version === 'lvm2' && !source && !!readThinVolumeManifest(manifest)
    if (isVolumeGroupAction(action)) return version === 'lvm2' && !source && !!readVolumeGroupManifest(manifest)
    return (action === 'mount' || action === 'unmount' || action === 'enable-mount-at-boot' || action === 'disable-mount-at-boot' || action === 'grow-filesystem' || isLVMGrowth(action) || isLVMMembership(action) || isPartitionGrowth(action)) && version === 'ext4' &&
      !!source && /^[0-9]{1,10}:[0-9]{1,10}$/u.test(source) &&
      (isLVMMembership(action) ? !!readLVMMembership(manifest) :
        action === 'grow-filesystem' || isLVMGrowth(action) || isPartitionGrowth(action) ? !!readMountGrowth(manifest, isPartitionGrowth(action)) :
        manifest === '{"read_only":true}' || manifest === '{"read_only":false}')
  }
  if (kind === 'site-file-quarantine') {
    return action === 'quarantine' && !!resource && validQuarantinePath(resource) && !!version && !!baseline_sha256 &&
      !!readQuarantineManifest(manifest) && !generation && !origin && !source && size === undefined
  }
  if (kind === 'workspace-archive') {
    const files = manifest && readArchiveManifest(manifest)
    return !!resource && !!generation && !baseline_sha256 && !origin && !version && !source &&
      !!files && (size ?? 0) === files.reduce((total, file) => total + (file.size ?? 0), 0) &&
      (action === 'archive' && !!workspaceArchiveFormat(resource) ||
        action === 'extract' && files.length === 1 && !!workspaceArchiveFormat(files[0].path))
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
  if (kind === 'site-native-lnmp-reclaim-cancel') {
    return action === 'cancel-reclaim' && label.safeParse(resource).success && label.safeParse(source).success &&
      !!baseline_sha256 && !!generation && !origin && !version && size === undefined && !manifest
  }
  if (kind === 'site-native-lnmp-provision') {
    const provision = readNativeLNMPProvisionPlan(manifest)
    return !!provision && action === 'provision' && provision.site === target && provision.version === version &&
      provision.sha256 === sha256 && artifact_sha256 === provision.database.target_sha256 && !!generation &&
      !resource && !origin && !baseline_sha256 && size === undefined && !source
  }
  if (kind === 'site-native-lnmp-database-init') {
    const database = readNativeLNMPDatabasePlan(manifest)
    return !!database && action === 'initialize' && target === database.site && database.sha256 === sha256 &&
      artifact_sha256 === database.target_sha256 && generation === sha256 && !version && !resource &&
      !origin && !baseline_sha256 && size === undefined && !source
  }
  if (kind === 'site-native-lnmp-package-install') {
    const packages = readNativeLNMPPackagePlan(manifest)
    return !!packages && action === 'install' && target === 'lnmp' && packages.sha256 === sha256 &&
      artifact_sha256 === packages.host_sha256 && !!generation && !version && !resource && !origin &&
      !baseline_sha256 && size === undefined && !source
  }
  if (kind === 'site-project-runtime-install') {
    const runtime = readRuntimeInstallPlan(manifest, generation)?.intent
    return !!runtime && action === 'install' && runtime.kind === target && runtime.version === version &&
      (Boolean(generation) || runtime.plan_sha256 === sha256) && runtime.archive_sha256 === artifact_sha256 &&
      !resource && !origin && !baseline_sha256 && size === undefined && !source
  }
  if (kind === 'site-container-lifecycle') {
    return !!manifest && validContainerLifecyclePlan(manifest, action) &&
      label.safeParse(resource).success && !!version && !!baseline_sha256 && (!generation || generation === artifact_sha256) &&
      !origin && size === undefined && !source
  }
  if (kind === 'site-docker-resource' || (kind === 'site-podman-resource' && manifest)) {
    return validEngineResourceBaseline(manifest, action, kind === 'site-podman-resource') && label.safeParse(resource).success && !!baseline_sha256 &&
      !version && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-native-lnmp-release') {
    const native = readNativeLNMPApproval(manifest)
    return !!native && !!version && native.current_version !== version && !!baseline_sha256 &&
      (action === 'deploy' || action === 'rollback' && native.mode !== 'install') &&
      native.candidate_sha256 === artifact_sha256 && !resource && !generation && !source && !origin && size === undefined
  }
  if (kind === 'site-gateway' && (action === 'apply' || action === 'adopt') && manifest) {
    const release = readGatewayReleasePlan(manifest)
    return !!release && release.target.name === target && release.target.version === version &&
      (action === 'adopt') === (release.changes[0]?.action === 'adopt') &&
      release.target.generation === artifact_sha256 && !!baseline_sha256 &&
      !resource && !generation && !source && !origin && size === undefined
  }
  if (kind === 'site-gateway' && action === 'retire' && manifest) {
    return !!readGatewayRetirement(manifest) && !!version && !!baseline_sha256 &&
      !resource && !generation && !source && !origin && size === undefined
  }
  if (kind === 'site-certificate-bind') {
    const certificate = action === 'automate' ? readGatewayACMEManifest(manifest) : action === 'bind' ? readGatewayCertificateManifest(manifest) : action === 'generate' ? readGatewaySelfSignedManifest(manifest) : undefined
    return !!certificate && certificate.domain === resource && !!version && !!baseline_sha256 &&
      !generation && !source && !origin && size === undefined
  }
  if (kind === 'compose-volume') {
    const volume = readComposeVolumeCatalogManifest(manifest)
    return action === 'remove-volume' && label.safeParse(resource).success && !!version && !!baseline_sha256 &&
      !generation && !origin && size === undefined && !source &&
      (manifest === undefined || !!volume && volume.target.project === target && volume.target.version === version &&
        volume.target.volume === resource)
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
    const candidate = release?.registration?.candidate ?? release?.target
    return !!release && candidate?.name === target && candidate.version === version && release.target.action === action &&
      (release.limit_edit?.artifact_sha256 ?? candidate.artifact_sha256) === artifact_sha256 &&
      !!baseline_sha256 && !resource && !generation && !origin && size === undefined && !source
  }
  if (kind === 'site-systemd' && resource) {
    return /^linux-host:[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/u.test(resource) &&
      !!source && /^plumego-site-[a-z0-9][a-z0-9-]{0,60}\.service$/u.test(source) && !!version && !!baseline_sha256 &&
      ['start', 'stop', 'restart', 'enable-at-boot', 'disable-at-boot'].includes(action) &&
      !manifest && !generation && !origin && size === undefined
  }
  if (manifest !== undefined) return false
  if (kind === 'compose' && action === 'uninstall') return false
  if (kind === 'workspace-copy' || kind === 'workspace-move') return !!resource && !!generation && !!source && source !== resource &&
    !baseline_sha256 && !origin && !manifest && !version && (size ?? 0) <= workspaceTransferLimit
  if (source !== undefined) return false
  if (kind === 'workspace-blob-upload') return !!resource && !!generation && !baseline_sha256 && !origin && (size ?? 0) <= workspaceUploadLimit
  if (kind === 'workspace-recycle') return (action === 'trash' || action === 'restore') && !!resource && !!generation && !!origin &&
    !baseline_sha256 && !manifest && !version && (size ?? 0) <= workspaceTransferLimit
  if (size !== undefined) return false
  if (kind === 'workspace-text-edit') return !!resource && !!generation && !!baseline_sha256 && !origin
  return !origin && generation === undefined && (resource === undefined || label.safeParse(resource).success)
})

const input = z.strictObject({ id: label, plan: localPlan })
export const localOperation = z.object({
  id: label, plan: localPlan, status: z.string(), requester: z.string(), approver: z.string().optional(), created_at: time,
  approved_until: time.optional(), claim_until: time.optional(),
  write_authorized_at: time.optional(), run_until: time.optional(),
  receipt: z.object({ sha256: hash, status: z.string(), state: z.string(), recovery: recoveryEvidence.optional(),
    certificate_acme: gatewayACMEEvidence.optional(), certificate_issued: gatewaySelfSignedEvidence.optional(), compose: composeDeploymentEvidence.optional(),
    project_data_backup: projectDataBackupEvidence.optional(),
    project_data_restore: projectDataRestoreEvidence.optional(),
    native_lnmp_release: nativeLNMPReleaseEvidence.optional(),
    native_lnmp_database: nativeLNMPDatabaseEvidence.optional(),
    native_lnmp_provision: nativeLNMPProvisionEvidence.optional(),
    native_lnmp_reclaim: nativeReclaimCancellation.optional(),
    runtime: runtimeEvidence.optional(), container: z.object({ container_id: hash }).optional(),
    pvc_recovery: pvcRecoveryEvidence.optional(), postgres_pitr: pitrEvidence.optional(), mysql_pitr: pitrEvidence.optional(),
    clickhouse_keeper: keeperEvidence.optional(), clickhouse_restore: clickHouseRestoreEvidence.optional(),
    cache_aof_restore: cacheAOFRestoreEvidence.optional() }).optional(),
}).refine(({ id, plan, status, receipt }) => {
  const initialized = receipt?.native_lnmp_database
  if (plan.kind === 'site-native-lnmp-database-init' && status === 'succeeded') {
    if (!initialized || receipt?.state !== 'initialized' || receipt.sha256 !== plan.sha256 ||
      initialized.operation_id !== id || initialized.plan_sha256 !== plan.sha256) return false
  } else if (initialized) return false
  const provisioned = receipt?.native_lnmp_provision
  const cancelled = receipt?.native_lnmp_reclaim
  if (plan.kind === 'site-native-lnmp-reclaim-cancel' && status === 'succeeded') {
    if (!cancelled || receipt?.state !== 'lnmp_reclaim_cancelled' || receipt.sha256 !== plan.sha256 ||
      cancelled.site !== plan.target || cancelled.recovery_point !== plan.source ||
      cancelled.approval_sha256 !== plan.artifact_sha256 || cancelled.recovery_sha256 !== plan.generation ||
      cancelled.tree_sha256 !== plan.baseline_sha256) return false
  } else if (cancelled) return false
  if (plan.kind === 'site-native-lnmp-provision' && status === 'succeeded') {
    const expected = readNativeLNMPProvisionPlan(plan.manifest)
    if (!expected || !provisioned || receipt?.state !== 'active' || receipt.sha256 !== plan.sha256 ||
      provisioned.database.plan_sha256 !== expected.database.sha256 || provisioned.release.version !== expected.version ||
      provisioned.release.artifact_sha256 !== expected.release_artifact_sha256) return false
  } else if (provisioned) return false
  if (plan.kind === 'site-native-lnmp-release') {
    if (!acceptsReleaseReceipt(plan, status, receipt)) return false
  } else if (receipt?.native_lnmp_release || receipt?.state === 'nginx_reload_pending') return false
  const restoration = receipt?.project_data_restore
  if (plan.kind === 'site-project-release' && plan.action === 'restore-data' &&
      (status === 'succeeded' || receipt?.state === 'recovery_objectives_missed')) {
    const details = readProjectReleaseManifest(plan.manifest)?.data_restore
    if (!details || !restoration || restoration.operation_id !== id || restoration.plan_sha256 !== plan.sha256 ||
        restoration.bundle !== details.plan.bundle) return false
    const limits = details.objectives
    const met = !limits || restoration.observed_rpo_ms <= limits.max_rpo_ms && restoration.observed_rto_ms <= limits.max_rto_ms
    return met ? status === 'succeeded' && receipt?.state === 'data_restored' : status === 'rejected' && receipt?.state === 'recovery_objectives_missed'
  }
  if (restoration) return false
  const backup = receipt?.project_data_backup
  if (plan.kind === 'site-project-release' && plan.action === 'backup-data' && status === 'succeeded') {
    return Boolean(backup && receipt?.state === 'data_backed_up' &&
      backup.id === readProjectReleaseManifest(plan.manifest)?.data_backup?.snapshot)
  }
  if (backup) return false
  if (plan.kind === 'site-project-release' && plan.action === 'reclaim-data' && status === 'succeeded') {
    return receipt?.state === 'data_reclaimed'
  }
  if (receipt?.state === 'compose_version_mismatch') {
    const approved = readComposeCatalogManifest(plan.manifest)
    const proof = receipt.compose
    return plan.kind === 'compose' && ['install', 'recreate', 'rollback'].includes(plan.action) &&
      status === 'rejected' && receipt.status === status && receipt.sha256 === plan.sha256 &&
      !!approved?.readiness_version && !!proof && !proof.uninstall &&
      proof.configuration_sha256 === approved.resolved.config_sha256 &&
      proof.services.length === approved.images.length && proof.services.every((service, index) =>
        service.service === approved.images[index].service && service.state === 'running' &&
        (service.health === 'none' || service.health === 'healthy'))
  }
  const proof = receipt?.compose?.uninstall
  if (plan.kind !== 'compose' || plan.action !== 'uninstall' || status !== 'succeeded') return !proof
  const manifest = readComposeCatalogManifest(plan.manifest)
  return Boolean(proof && manifest?.uninstall && receipt?.state === 'uninstalled' &&
    receipt.compose?.configuration_sha256 === manifest.resolved.config_sha256 &&
    sameComposeUninstall(manifest.uninstall, proof))
})
export const localOperationPage = z.object({ items: z.array(localOperation).max(50), next: label.optional() })

export type LocalPlan = z.infer<typeof input>
export type LocalOperation = z.infer<typeof localOperation>
export type SiteRecoveryEvidence = z.infer<typeof recoveryEvidence>
export type WorkspaceRecycleItem = { id: string; path: string; sha256: string; origin?: string; size?: number }
export type WorkspaceRecycleBatch = {
  workspace: string; generation: string; action: 'trash' | 'restore'; items: WorkspaceRecycleItem[]
}

export type WorkspaceCopyBatch = {
  workspace: string; generation: string; items: { id: string; source: string; target: string; sha256: string; size?: number }[]
}

export function parsePlan(raw: string): LocalPlan | undefined {
  try {
    const result = input.safeParse(JSON.parse(raw))
    if (!result.success) return undefined
    const plan = result.data.plan
    if ((plan.kind === 'site-gateway' && (plan.action === 'apply' || plan.action === 'adopt') || plan.kind === 'compose-volume') && plan.manifest) return undefined
    if (plan.kind === 'site-file-quarantine' && readQuarantineManifest(plan.manifest)?.receipt_id !== result.data.id) return undefined
    if (plan.kind === 'site-native-lnmp-package-install' || plan.kind === 'site-native-lnmp-database-init' || plan.kind === 'site-native-lnmp-provision' ||
      plan.kind === 'site-native-lnmp-reclaim-cancel') return undefined
    if ((plan.kind === 'site-project-runtime-install' || plan.kind === 'site-container-lifecycle') && plan.generation) return undefined
    if (plan.kind === 'site-certificate-bind') {
      if (plan.action === 'generate') return undefined
      const certificate = plan.action === 'automate' ? readGatewayACMEManifest(plan.manifest) : readGatewayCertificateManifest(plan.manifest)
      if (certificate?.catalog_generation) return undefined
    }
    if (plan.kind === 'site-cache-aof-restore' && readCacheAOFRestorePlan(plan.manifest)?.catalog_generation) return undefined
    if (plan.kind === 'site-recovery-drill' && readRecoverySummary(plan.manifest)?.catalog_generation) return undefined
    return ['workspace-text-edit', 'workspace-recycle', 'workspace-blob-upload', 'workspace-copy', 'workspace-move', 'workspace-archive'].includes(plan.kind) ? undefined : result.data
  } catch {
    return undefined
  }
}

export function readOperations(path: string, signal: AbortSignal) {
  return request(path, { signal }, localOperationPage)
}

export function readOperation(path: string, signal: AbortSignal) {
  return request(path, { signal }, localOperation)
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

export type OperationDecision = 'approve' | 'cancel' | 'abandon' | 'publish-recovery-files' | 'resume-lnmp-provision' | 'resume-nginx-reload'

export function reviewPlan(path: string, entry: LocalOperation, decision: OperationDecision) {
  return request(path + '/' + encodeURIComponent(entry.id) + '/review', {
    method: 'PUT', body: JSON.stringify({ sha256: entry.plan.sha256, action: decision }),
  }, localOperation)
}
