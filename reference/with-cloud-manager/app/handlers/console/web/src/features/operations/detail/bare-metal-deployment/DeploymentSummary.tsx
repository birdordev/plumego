import { translate } from '../../../../shared/i18n/runtime'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { timestamp } from '../../../../shared/display/time'
import type { Deployment } from './schema'

const states = {
  pending: translate('ui.waiting_for_return_on_start_up_and_installation'),
  installed: translate('ui.installer_reported_complete'),
  failed: translate('ui.installer_reported_failure'),
  boot_failed: translate('ui.turning_off_failed'),
  expired: translate('ui.the_payback_period_is_over'),
} satisfies Record<Deployment['state'], string>

export function DeploymentSummary({ deployment, bootStatus }: { deployment: Deployment; bootStatus: string }) {
  const state = deployment.state === 'pending' && bootStatus === 'succeeded' ? translate('ui.waiting_for_installation_returns') : states[deployment.state]
  return <DetailFields fields={[
    [translate('ui.deployment_of_id'), deployment.id],
    [translate('ui.deployment_status'), state],
    [translate('ui.physical_system_uuid'), deployment.system_id],
    [translate('ui.one_time_pxe_operation'), deployment.stage_operation],
    [translate('ui.installer_service_subject'), deployment.installer_id],
    [translate('ui.installation_of_images_sha_256'), deployment.image_sha256],
    [translate('ui.payback_deadline'), timestamp(deployment.expires_at)],
    ...(deployment.recorded_at ? [
      [translate('ui.installation_of_evidence_sha_256'), deployment.evidence_sha256],
      [translate('ui.payback_time'), timestamp(deployment.recorded_at)],
    ] as const : []),
  ]} />
}
