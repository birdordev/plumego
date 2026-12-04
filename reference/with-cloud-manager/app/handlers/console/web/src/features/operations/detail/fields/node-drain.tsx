import type { DetailField } from '../../../../shared/components/DetailFields'
import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import type { OperationDetail } from '../schema'

export function nodeDrainFields(drain: NonNullable<OperationDetail['node_drain_intent']>): DetailField[] {
  const phases = {
    pending: translate('kubernetes.drain.pending'),
    armed: translate('kubernetes.drain.armed'),
    absent: translate('kubernetes.drain.absent'),
  }
  const absent = drain.steps.filter((item) => item.phase === 'absent').length
  return [
    [translate('kubernetes.nodes.name'), drain.name + ' / ' + drain.uid],
    [translate('kubernetes.drain.pods'), <details>
      <summary>{translate('kubernetes.drain.progress', formatNumber(absent), formatNumber(drain.steps.length))}</summary>
      <ul>{drain.steps.map((item) => <li key={item.uid}>{item.namespace}/{item.name} · {phases[item.phase]}
        {item.storage_fingerprint && <span className="minor">{translate('kubernetes.drain.storage_bound')}</span>}
      </li>)}</ul>
    </details>],
  ]
}
