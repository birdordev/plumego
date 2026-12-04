import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { LimitRangeDetails } from './LimitRangeDetails'
import { QuotaDetails } from './QuotaDetails'
import { namespacePolicyPageSchema, type ClusterNamespacePolicy } from './schema'

const readPolicies = clusterSnapshotReader('namespace-policies', namespacePolicyPageSchema)
const columns = [translate('ui.name'), translate('ui.namespace'), translate('ui.type'),
  translate('kubernetes.namespace_policies.details')]

function policyRow(policy: ClusterNamespacePolicy) {
  return {
    key: policy.uid,
    cells: [policy.name, policy.namespace, policy.kind, <details>
      <summary>{translate('kubernetes.namespace_policies.details')}</summary>
      {policy.quota && <QuotaDetails quota={policy.quota} />}
      {policy.limit_range && <LimitRangeDetails ranges={policy.limit_range} />}
    </details>],
  }
}

export default function NamespacePoliciesPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readPolicies} label={translate('kubernetes.namespace_policies.title')}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(policyRow)} />}
  </ClusterSnapshotPanel>
}
