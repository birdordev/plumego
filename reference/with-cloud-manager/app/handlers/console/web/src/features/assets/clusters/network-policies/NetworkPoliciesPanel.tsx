import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { DirectionDetails } from './DirectionDetails'
import { networkPolicyPageSchema, type ClusterNetworkPolicy } from './schema'

const readPolicies = clusterSnapshotReader('network-policies', networkPolicyPageSchema)
const columns = [translate('ui.name'), translate('ui.namespace'), translate('kubernetes.network_policies.pod_selector'),
  translate('kubernetes.network_policies.ingress'), translate('kubernetes.network_policies.egress')]

function policyRow(policy: ClusterNetworkPolicy) {
  return { key: policy.uid, cells: [policy.name, policy.namespace,
    policy.pod_selector === 'all' ? translate('kubernetes.network_policies.all_pods') : translate('kubernetes.network_policies.filtered_pods'),
    <DirectionDetails direction={policy.ingress} />, <DirectionDetails direction={policy.egress} />] }
}

export default function NetworkPoliciesPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readPolicies} label={translate('kubernetes.network_policies.title')}>
    {(items) => <>
      <p>{translate('kubernetes.network_policies.declared_rules')}</p>
      <ConsoleTable columns={columns} rows={items.map(policyRow)} />
    </>}
  </ClusterSnapshotPanel>
}
