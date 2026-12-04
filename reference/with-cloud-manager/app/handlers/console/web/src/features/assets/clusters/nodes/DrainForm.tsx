import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { OperationForm } from '../../../operations/forms/OperationForm'
import { maxDrainReportLength, parseDrainReport } from './drain-report'
import type { ClusterNode } from './schema'
import type { NodeCluster } from './view'

export function showNodeDrain(base: string, cluster: NodeCluster, snapshot: string, node: ClusterNode) {
  openDetail(translate('kubernetes.drain.action'), (stamp) => <>
    <p>{node.name}<span className="minor">{node.uid}</span></p>
    <p className="hint">{translate('kubernetes.drain.hint')}</p>
    <OperationForm stamp={stamp} target={base + '/kubernetes-nodes/drain'} revision={cluster.ownership_revision}
      submitLabel={translate('kubernetes.drain.action')} payload={(form) => {
        const payload = parseDrainReport(form.get('report'), base, cluster, snapshot, node)
        if (!payload) throw new Error(translate('kubernetes.drain.invalid_report'))
        if ('storageBlocked' in payload) throw new Error(translate('kubernetes.drain.storage_blocked'))
        return payload
      }}>
      <label>{translate('kubernetes.drain.report')}
        <textarea name="report" rows={6} maxLength={maxDrainReportLength} spellCheck={false} required />
      </label>
    </OperationForm>
  </>)
}
