import { dateText } from '../format'
import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { projectServiceAction, projectStartupAction, type ProjectReleaseManifest } from './release-schema'
import { projectStartupLabel } from './observation'

const previousLabels = {
  absent: () => translate('delivery.project_release_absent'),
  active: () => translate('delivery.project_release_active'),
  inactive: () => translate('delivery.project_release_inactive'),
  failed: () => translate('delivery.project_release_failed'),
  retired: () => translate('project_retirement.retired'),
}

export function projectReleaseFields({ target, previous_state, previous_fragment_sha256, previous_startup, limit_edit, registration, data_backup, data_reclaim, data_restore, data_seed }: ProjectReleaseManifest): DetailField[] {
  if (registration) {
    const { candidate, draft } = registration
    return [
      [translate('project_registration.template'), target.name + ' · ' + target.version],
      [translate('pod.release_version'), candidate.version],
      [translate('delivery.project_runtime'), candidate.runtime],
      [translate('delivery.project_release_candidate_unit'), <code>{candidate.fragment_sha256}</code>],
      [translate('delivery.project_release_limits'), translate('delivery.project_release_limits_value', candidate.cpu_milli, candidate.memory_mib)],
      ...(candidate.stop_timeout_seconds ? [[translate('project_registration.stop_timeout_seconds'),
        candidate.stop_timeout_seconds] as const] : []),
      ...(draft.upload ? [
        [translate('project_artifact_intake.upload_id'), draft.upload.id] as const,
        [translate('project_artifact_intake.file'), <bdi>{draft.upload.path}</bdi>] as const,
        [translate('project_artifact_intake.digest'), <code>{draft.upload.sha256}</code>] as const,
      ] : []),
      [translate('project_registration.effect'), translate('project_registration.register_only')],
    ]
  }
  if (data_seed) return [
    [translate('project_data_seed.project'), data_seed.project],
    [translate('project_data_seed.source'), <code>{data_seed.source.operation}</code>],
    [translate('project_data_restore.tree'), <code>{data_seed.source.tree_sha256}</code>],
    [translate('project_data_seed.template'), <code>{data_seed.policy_sha256}</code>],
    [translate('project_registration.effect'), translate('project_data_seed.effect')],
  ]
  if (data_restore) return [
    [translate('project_data_backup.snapshot'), <code>{data_restore.plan.snapshot.id}</code>],
    [translate('project_data_backup.manifest_digest'), <code>{data_restore.plan.snapshot.manifest_sha256}</code>],
    [translate('project_data_restore.reference'), dateText(data_restore.plan.reference_at)],
    [translate('project_data_restore.snapshot_at'), dateText(data_restore.plan.snapshot_at)],
    [translate('project_data_restore.bundle'), <code>{data_restore.plan.bundle}</code>],
    [translate('project_data_restore.effect'), <code>{data_restore.plan.destination_sha256}</code>],
    ...(data_restore.objectives ? [[translate('delivery.recovery_objectives'),
      translate('delivery.recovery_objective_values', data_restore.objectives.max_rpo_ms,
        data_restore.objectives.max_rto_ms)] as const] : []),
  ]
  if (data_reclaim) return [
    [translate('project_data_reclaim.backup'), <code>{data_reclaim.source.operation}</code>],
    [translate('project_data_backup.snapshot'), <code>{data_reclaim.plan.snapshot.id}</code>],
    [translate('project_data_backup.manifest_digest'), <code>{data_reclaim.plan.snapshot.manifest_sha256}</code>],
    [translate('project_data_backup.tree'), <code>{data_reclaim.plan.tree_sha256}</code>],
    [translate('project_reclaim.protect_until'), dateText(data_reclaim.plan.protect_until)],
    [translate('project_registration.effect'), translate('project_data_reclaim.effect')],
  ]
  if (data_backup) return [
    [translate('project_data_backup.snapshot'), <code>{data_backup.snapshot}</code>],
    [translate('project_data_backup.tree'), <code>{data_backup.tree_sha256}</code>],
    [translate('project_registration.effect'), translate('project_data_backup.effect')],
  ]
  if (target.reclaim) return [
    [translate('project_reclaim.protect_until'), dateText(target.reclaim.protect_until)],
    [translate('project_reclaim.versions'), String(target.reclaim.versions)],
    [translate('project_reclaim.archive_digest'), <code>{target.reclaim.profiles_sha256}</code>],
    [translate('project_registration.effect'), translate('project_reclaim.effect')],
  ]
  const fields: DetailField[] = [
    [translate('pod.release_version'), target.version],
    [translate('delivery.project_runtime'), target.runtime],
    [translate('delivery.project_release_previous_state'), previousLabels[previous_state]()],
    [translate('delivery.project_release_previous_unit'), previous_fragment_sha256 ? <code>{previous_fragment_sha256}</code> : '—'],
  ]
  if (target.action === 'retire') {
    fields.push([translate('project_registration.effect'), translate('project_retirement.effect')])
    if (previous_startup) fields.push([translate('host_service.boot_status'), projectStartupLabel(previous_startup)])
    return fields
  }
  if (!projectServiceAction(target.action)) {
    if (limit_edit) fields.push([translate('delivery.project_release_default_limits'),
      translate('delivery.project_release_limits_value', target.cpu_milli, target.memory_mib)])
    const limits = limit_edit?.limits ?? target
    if (target.stop_timeout_seconds) fields.push([translate('project_registration.stop_timeout_seconds'), target.stop_timeout_seconds])
    fields.push(
      [translate('delivery.project_release_candidate_unit'), <code>{limit_edit?.fragment_sha256 ?? target.fragment_sha256}</code>],
      [translate('delivery.project_release_limits'), translate('delivery.project_release_limits_value', limits.cpu_milli, limits.memory_mib)],
    )
  }
  if (projectStartupAction(target.action)) {
    fields.push(
      [translate('host_service.boot_status'), projectStartupLabel(previous_startup)],
      [translate('delivery.project_startup_target'), projectStartupLabel(target.action === 'enable-at-boot' ? 'enabled' : 'disabled')],
    )
  } else if (target.action !== 'stop') {
    const readiness = target.versioned_readiness
      ? translate('delivery.project_release_versioned_readiness')
      : target.readiness_probe ? translate('delivery.project_release_http_readiness') : translate('delivery.project_release_process_readiness')
    fields.push([translate('delivery.project_release_readiness'), readiness])
  }
  return fields
}
