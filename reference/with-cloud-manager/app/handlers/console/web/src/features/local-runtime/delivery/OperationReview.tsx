import { useEffect, useRef, useState } from 'react'
import { sessionSnapshot } from '@/features/session/store'
import { requestErrorMessage } from '@/shared/api/requests'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { readRecoverySummary, reviewPlan, type LocalOperation, type OperationDecision, type WorkspaceRecycleBatch } from './api'
import { operationReceiptLabel, operationStatuses } from './labels'
import { ComposeDeploymentDetails } from './compose/ComposeDeploymentDetails'
import { ComposeUninstallDetails } from './compose/ComposeUninstallDetails'
import { PlanDetails } from './PlanDetails'
import { nativeLNMPProvisionReceiptFields } from './native-lnmp/provision-fields'
import { nativeLNMPReleaseFields } from './native-lnmp/NativeLNMPReleaseFields'
import { RecoveryEvidence } from './RecoveryEvidence'
import { NativeReclaimStatus } from './retirement/NativeReclaimStatus'
import { readGatewayRetirement } from './gateway-retirement'
import { readPVCRecoveryPlan } from './pvcRecovery'
import { readMySQLPITRPlan, readPostgresPITRPlan } from './pitr'
import { readKeeperPlan } from './keeper'
import { readClickHouseRestorePlan } from './clickHouseRestore'
import { readCacheAOFRestorePlan } from './cacheAOFRestore'
import { WorkspaceRestoreAction } from '../files/WorkspaceRestoreAction'
import { submitTrackedWorkspaceBatch } from '../files/workspace-tracked-batch'

export function OperationReview({ target, entry, saved }: { target: string; entry: LocalOperation; saved: (entry: LocalOperation) => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [restoreDraft, setRestoreDraft] = useState<WorkspaceRecycleBatch>()
  const restoreJob = useRef<AbortController>(null)
  useEffect(() => () => restoreJob.current?.abort(), [])
  const session = sessionSnapshot()
  const anotherUser = session?.profile.principal !== entry.requester
  const admin = session?.project.role === 'admin'
  const approver = session?.project.role === 'approver'
  const { plan, receipt } = entry
  const abandonAfter = plan.kind === 'site-firewall' && plan.manifest && entry.write_authorized_at ? entry.run_until : entry.claim_until
  const claimExpired = abandonAfter && new Date(abandonAfter) <= new Date()
  const completedRetirement = entry.status === 'succeeded' && receipt?.status === 'succeeded' &&
    receipt.state === 'retired' && receipt.sha256 === plan.sha256 && plan.kind === 'site-gateway' &&
    plan.action === 'retire' && readGatewayRetirement(plan.manifest)
  const completedRecovery = plan.kind === 'site-recovery-drill' &&
    (receipt?.state === 'restored' || receipt?.state === 'recovery_objectives_missed')
  const recovery = plan.kind === 'site-recovery-drill' ? readRecoverySummary(plan.manifest) : undefined
  const resumeAfter = entry.status === 'approved' ? entry.approved_until : entry.claim_until
  const canPublishRecoveryFiles = approver && anotherUser && recovery && !recovery.mode &&
    (!recovery.protect_until || new Date(recovery.protect_until) > new Date()) &&
    receipt?.state === 'recovery_files_pending' && (entry.status === 'uncertain' || entry.status === 'approved') &&
    resumeAfter && new Date(resumeAfter) <= new Date()
  const canResumeReload = approver && anotherUser && entry.write_authorized_at &&
    plan.kind === 'site-native-lnmp-release' && receipt?.state === 'nginx_reload_pending' &&
    (entry.status === 'uncertain' || entry.status === 'approved') && resumeAfter && new Date(resumeAfter) <= new Date()
  const canResumeProvision = approver && anotherUser && entry.write_authorized_at &&
    plan.kind === 'site-native-lnmp-provision' && receipt?.status === 'uncertain' &&
    /^lnmp_provision_(preflight|packages|database|bundle|release)$/u.test(receipt.state) &&
    (entry.status === 'uncertain' || entry.status === 'approved') && resumeAfter && new Date(resumeAfter) <= new Date()
  const pvc = plan.kind === 'site-pvc-recovery' && readPVCRecoveryPlan(plan.manifest)
  const pvcReceipt = pvc && receipt?.pvc_recovery
  const pitr = plan.kind === 'site-mysql-pitr' ? readMySQLPITRPlan(plan.manifest) :
    plan.kind === 'site-postgres-pitr' ? readPostgresPITRPlan(plan.manifest) : undefined
  const pitrReceipt = plan.kind === 'site-mysql-pitr' ? receipt?.mysql_pitr : receipt?.postgres_pitr
  const keeper = plan.kind === 'site-clickhouse-keeper' && readKeeperPlan(plan.manifest)
  const keeperReceipt = keeper && receipt?.clickhouse_keeper
  const chRestore = plan.kind === 'site-clickhouse-restore' && readClickHouseRestorePlan(plan.manifest)
  const chReceipt = chRestore && receipt?.clickhouse_restore
  const cacheRecovery = plan.kind === 'site-cache-aof-restore' && readCacheAOFRestorePlan(plan.manifest)
  const cacheReceipt = cacheRecovery && receipt?.cache_aof_restore
  const restorable = admin && plan.kind === 'workspace-recycle' && plan.action === 'trash' && entry.status === 'succeeded' &&
    receipt?.state === 'trashed'

  async function decide(action: OperationDecision) {
    setError('')
    setBusy(true)
    try {
      saved(await reviewPlan(target, entry, action))
    } catch (reason) {
      setError(requestErrorMessage(reason))
    } finally {
      setBusy(false)
    }
  }

  async function restore() {
    if (!plan.resource || !plan.generation || restoreJob.current) return
    const draft: WorkspaceRecycleBatch = restoreDraft ?? { workspace: plan.target, generation: plan.generation, action: 'restore',
      items: [{ id: crypto.randomUUID(), path: plan.resource, sha256: plan.artifact_sha256, origin: entry.id, size: plan.size }] }
    setRestoreDraft(draft)
    setError('')
    setBusy(true)
    const job = new AbortController()
    restoreJob.current = job
    try {
      await submitTrackedWorkspaceBatch(target.replace(/\/operations$/u, '/file-workspaces'), { action: 'recycle', payload: draft },
        job.signal, ([item]) => saved(item))
    } catch (reason) {
      if (!job.signal.aborted) setError(requestErrorMessage(reason))
    } finally {
      restoreJob.current = null
      if (!job.signal.aborted) setBusy(false)
    }
  }

  return <section>
    <h3>{entry.id}</h3>
    <PlanDetails plan={plan} />
    <DetailFields fields={[
      [translate('ui.status'), operationStatuses[entry.status] ?? entry.status],
      [translate('delivery.requester'), entry.requester],
      [translate('ui.approver'), entry.approver ?? '—'],
      [translate('pod.created'), dateText(entry.created_at)],
      [translate('delivery.write_authorized_at'), entry.write_authorized_at ? dateText(entry.write_authorized_at) : '—'],
      [translate('delivery.claim_until'), entry.claim_until ? dateText(entry.claim_until) : '—'],
      [translate('delivery.run_until'), entry.run_until ? dateText(entry.run_until) : '—'],
      [translate('pod.release_receipt'), receipt ? operationReceiptLabel(plan.kind, receipt.state) : '—'],
      ...(receipt?.native_lnmp_database ? [
        [translate('delivery.lnmp_database_identity'), <code>{receipt.native_lnmp_database.mysql_server_sha256}</code>] as const,
      ] : []),
      ...(receipt?.native_lnmp_provision ? nativeLNMPProvisionReceiptFields(receipt.native_lnmp_provision) : []),
      ...(receipt?.native_lnmp_release ? nativeLNMPReleaseFields(receipt.native_lnmp_release) : []),
      ...(receipt?.certificate_issued ? [
        [translate('certificates.fingerprint'), <code>{receipt.certificate_issued.leaf_sha256}</code>],
        [translate('certificates.expires_at'), dateText(receipt.certificate_issued.expires_at)],
      ] as const : []),
      ...(receipt?.certificate_acme ? [
        [translate('certificates.fingerprint'), <code>{receipt.certificate_acme.leaf_sha256}</code>],
        [translate('certificates.expires_at'), dateText(receipt.certificate_acme.expires_at)],
      ] as const : []),
      ...(receipt?.container ? [[translate('container_monitor.container_id'), <code>{receipt.container.container_id}</code>]] as const : []),
      ...(receipt?.project_data_restore ? [
        [translate('project_data_restore.bundle'), <code>{receipt.project_data_restore.bundle}</code>],
        [translate('project_data_restore.tree'), <code>{receipt.project_data_restore.tree_sha256}</code>],
        [translate('recovery_ledger.rpo'), translate('project_data_restore.duration', receipt.project_data_restore.observed_rpo_ms)],
        [translate('recovery_ledger.rto'), translate('project_data_restore.duration', receipt.project_data_restore.observed_rto_ms)],
      ] as const : []),
      ...(receipt?.project_data_backup ? [
        [translate('project_data_backup.snapshot'), <code>{receipt.project_data_backup.id}</code>],
        [translate('project_data_backup.manifest_digest'), <code>{receipt.project_data_backup.manifest_sha256}</code>],
        [translate('project_data_backup.payload_digest'), <code>{receipt.project_data_backup.payload_sha256}</code>],
      ] as const : []),
      ...(receipt?.runtime ? [
        [translate('delivery.runtime_binary_digest'), <code>{receipt.runtime.runtime_sha256}</code>],
        [translate('delivery.runtime_tree_digest'), <code>{receipt.runtime.tree_sha256}</code>],
      ] as const : []),
      ...(pitrReceipt ? [[translate('delivery.pitr_seal'), <code>{pitrReceipt.seal_sha256}</code>]] as const : []),
      ...(keeperReceipt ? [[translate('delivery.keeper_healthy_replicas'), keeperReceipt.healthy_replicas]] as const : []),
      ...(cacheReceipt ? [
        [translate('delivery.cache_verified_shards'), cacheReceipt.verified_shards],
        ...(cacheReceipt.verified_slots > 0 ? [[translate('delivery.cache_verified_slots'), cacheReceipt.verified_slots]] as const : []),
        [translate('delivery.cache_observation'), <code>{cacheReceipt.observation_sha256}</code>],
      ] as const : []),
      ...(chReceipt ? [[translate('delivery.ch_verified_shards'), chReceipt.verified_shards]] as const : []),
    ]} />
    {receipt?.compose && (receipt.compose.uninstall
      ? <ComposeUninstallDetails resources={receipt.compose.uninstall} complete />
      : <ComposeDeploymentDetails evidence={receipt.compose} />)}
    {completedRetirement && completedRetirement.native_reclaim_tree_sha256 &&
      <NativeReclaimStatus target={target + '/' + encodeURIComponent(entry.id)} approval={plan.sha256} />}
    {completedRetirement && <p role="status">{completedRetirement.reclaim_runtime ?
      translate('delivery.retirement_verified_reclaimed') : translate('delivery.retirement_verified_stopped')}</p>}
    {completedRecovery && (receipt?.recovery ? <RecoveryEvidence evidence={receipt.recovery} /> :
      <p>{translate('delivery.recovery_no_measurements')}</p>)}
    {pvc && pvcReceipt && <RecoveryEvidence evidence={{ ...pvcReceipt, max_rpo_ms: pvc.max_rpo_ms,
      max_rto_ms: pvc.max_rto_ms, recovery_point_at: pvc.recovery_point_at, file_sample_sha256: pvcReceipt.sample_sha256 }} />}
    {pitr && pitrReceipt && <RecoveryEvidence evidence={{ ...pitrReceipt, max_rpo_ms: pitr.max_rpo_ms,
      max_rto_ms: pitr.max_rto_ms, recovery_point_at: pitrReceipt.last_commit_at, row_sample_sha256: pitrReceipt.sample_sha256 }} />}
    {keeper && keeperReceipt && <RecoveryEvidence evidence={{ ...keeperReceipt, max_rpo_ms: keeper.max_rpo_ms,
      max_rto_ms: keeper.max_rto_ms, recovery_point_at: keeper.recovery_point_at }} />}
    {cacheRecovery && cacheReceipt && <RecoveryEvidence evidence={{ ...cacheReceipt, max_rpo_ms: cacheRecovery.max_rpo_ms,
      max_rto_ms: cacheRecovery.max_rto_ms, recovery_point_at: cacheRecovery.window_start }} />}
    {chRestore && chReceipt && <RecoveryEvidence evidence={{ ...chReceipt, max_rpo_ms: chRestore.max_rpo_ms,
      max_rto_ms: chRestore.max_rto_ms, recovery_point_at: chRestore.window_start }} />}
    <div className="row-actions">
      {entry.status === 'requested' && approver && anotherUser ?
        <button type="button" disabled={busy} onClick={() => { void decide('approve') }}>{translate('ui.approve')}</button> : null}
      {canPublishRecoveryFiles ?
        <button type="button" disabled={busy} onClick={() => { void decide('publish-recovery-files') }}>{translate('delivery.approve_recovery_files')}</button> : null}
      {canResumeReload ?
        <button type="button" disabled={busy} onClick={() => { void decide('resume-nginx-reload') }}>{translate('native_lnmp_receipt.resume_reload')}</button> : null}
      {canResumeProvision ?
        <button type="button" disabled={busy} onClick={() => { void decide('resume-lnmp-provision') }}>{translate('delivery.approve_lnmp_provision_resume')}</button> : null}
      {(entry.status === 'requested' || entry.status === 'approved') && admin ?
        <button type="button" disabled={busy} onClick={() => { void decide('cancel') }}>{translate('delivery.cancel')}</button> : null}
      {entry.status === 'uncertain' && admin && anotherUser && claimExpired ?
        <button type="button" disabled={busy} onClick={() => { void decide('abandon') }}>{translate('delivery.abandon')}</button> : null}
      {restorable ? <WorkspaceRestoreAction target={target.replace(/\/operations$/u, '/file-workspaces')}
        workspace={plan.target} generation={plan.generation} path={plan.resource} busy={busy} restore={restore} /> : null}
    </div>
    {error ? <p role="alert">{error}</p> : null}
  </section>
}
