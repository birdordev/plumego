import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { projectServiceAction, projectStartupAction, type ProjectReleaseManifest } from './release-schema'
import { projectStartupLabel } from './observation'

const previousLabels = {
  absent: () => translate('delivery.project_release_absent'),
  active: () => translate('delivery.project_release_active'),
  inactive: () => translate('delivery.project_release_inactive'),
  failed: () => translate('delivery.project_release_failed'),
}

export function projectReleaseFields({ target, previous_state, previous_fragment_sha256, previous_startup, limit_edit, registration }: ProjectReleaseManifest): DetailField[] {
  if (registration) {
    const { candidate } = registration
    return [
      [translate('project_registration.template'), target.name + ' · ' + target.version],
      [translate('pod.release_version'), candidate.version],
      [translate('delivery.project_runtime'), candidate.runtime],
      [translate('delivery.project_release_candidate_unit'), <code>{candidate.fragment_sha256}</code>],
      [translate('delivery.project_release_limits'), translate('delivery.project_release_limits_value', candidate.cpu_milli, candidate.memory_mib)],
      [translate('project_registration.effect'), translate('project_registration.register_only')],
    ]
  }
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
    fields.push([translate('delivery.project_release_readiness'), target.readiness_probe
      ? translate('delivery.project_release_http_readiness') : translate('delivery.project_release_process_readiness')])
  }
  return fields
}
