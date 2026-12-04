import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { AutoscalerDetails, BudgetDetails } from './PolicyDetails'
import { workloadPolicyPageSchema, type ClusterWorkloadPolicy } from './schema'

const readPolicies = clusterSnapshotReader('workload-policies', workloadPolicyPageSchema)
const columns = [
  translate('ui.name'), translate('ui.namespace'), translate('ui.type'),
  translate('kubernetes.workload_policies.observation'), translate('kubernetes.workload_policies.details'),
]

function policyRow(policy: ClusterWorkloadPolicy) {
  return {
    key: policy.uid,
    cells: [policy.name, policy.namespace, policy.kind,
      policy.observed ? translate('kubernetes.workload_policies.observed') : translate('kubernetes.workload_policies.unconfirmed'),
      <details>
        <summary>{translate('kubernetes.workload_policies.details')}</summary>
        {policy.kind === 'HorizontalPodAutoscaler'
          ? <AutoscalerDetails autoscaler={policy.autoscaler} />
          : <BudgetDetails budget={policy.disruption_budget} />}
      </details>],
  }
}

export default function WorkloadPoliciesPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readPolicies} label={translate('kubernetes.workload_policies.title')}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(policyRow)} />}
  </ClusterSnapshotPanel>
}
