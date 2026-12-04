import { DetailFields } from '../../../../shared/components/DetailFields'
import { translate } from '../../../../shared/i18n/runtime'
import type { ClusterNode } from './schema'

export function NodeConditions({ conditions }: { conditions: ClusterNode['conditions'] }) {
  if (!conditions) return translate('kubernetes.nodes.condition_unreported')

  const labels = [
    ['memory_pressure', translate('kubernetes.nodes.memory_pressure')],
    ['disk_pressure', translate('kubernetes.nodes.disk_pressure')],
    ['pid_pressure', translate('kubernetes.nodes.pid_pressure')],
    ['network_unavailable', translate('kubernetes.nodes.network_unavailable')],
  ] as const
  const states = {
    True: translate('kubernetes.nodes.condition_active'),
    False: translate('kubernetes.nodes.condition_inactive'),
    Unknown: translate('kubernetes.nodes.unknown'),
  }
  const fields = labels.map(([condition, label]) => {
    const state = conditions[condition]
    return [label, state ? states[state] : translate('kubernetes.nodes.condition_unreported')] as const
  })
  const active = Object.values(conditions).filter((value) => value === 'True').length
  return <details>
    <summary>{active ? translate('kubernetes.nodes.condition_active_count', active) : translate('kubernetes.nodes.conditions')}</summary>
    <DetailFields fields={fields} />
  </details>
}
