import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { ComposeDeploymentEvidence } from './deployment-evidence'

const state = {
  running: translate('ui.running'),
  created: translate('container_monitor.state_created'),
  exited: translate('container_monitor.state_exited'),
  dead: translate('container_monitor.state_dead'),
}

const health = {
  none: translate('container_monitor.health_none'),
  healthy: translate('container_monitor.health_healthy'),
  unhealthy: translate('container_monitor.health_unhealthy'),
  starting: translate('container_monitor.health_starting'),
  unknown: translate('ui.unknown'),
}

export function ComposeDeploymentDetails({ evidence }: { evidence: ComposeDeploymentEvidence }) {
  return <section aria-label={translate('compose_diff.deployment_evidence')}>
    <h4>{translate('compose_diff.deployment_evidence')}</h4>
    <DetailFields fields={[[translate('compose_diff.configuration_digest'), <code>{evidence.configuration_sha256}</code>]]} />
    <ConsoleTable columns={[translate('container_monitor.service'), translate('container_monitor.container_id'),
      translate('delivery.container_image_id'), translate('ui.status'), translate('container_monitor.health')]}
      rows={evidence.services.map((entry) => ({
        key: entry.service,
        cells: [entry.service, <code>{entry.container_id}</code>, <code>{entry.image_id}</code>,
          state[entry.state], health[entry.health]],
      }))} />
  </section>
}
