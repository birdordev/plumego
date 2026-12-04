import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { claimPageSchema, type ClusterClaim } from './schema'

const readClaims = clusterSnapshotReader('claims', claimPageSchema)

const phase = {
  Pending: translate('kubernetes.claims.pending'),
  Bound: translate('kubernetes.claims.bound'),
  Lost: translate('kubernetes.claims.lost'),
  Unknown: translate('kubernetes.claims.unknown'),
}

const columns = [
  translate('ui.name'), translate('ui.namespace'), translate('kubernetes.claims.phase'),
  translate('kubernetes.claims.storage_class'), translate('kubernetes.claims.requested'), translate('kubernetes.claims.capacity'),
  translate('kubernetes.claims.volume'), translate('kubernetes.claims.access_modes'),
]

function toRow(claim: ClusterClaim) {
  return {
    key: claim.uid,
    cells: [
      claim.name, claim.namespace, claim.deleting ? translate('kubernetes.claims.deleting') : phase[claim.phase],
      claim.storage_class, claim.requested_storage, claim.capacity,
      claim.volume && <>{claim.volume.name}{claim.volume.reclaim_policy && <span className="minor">{translate('kubernetes.claims.reclaim_policy', claim.volume.reclaim_policy)}</span>}{claim.volume.node_bound && <span className="minor">{translate('kubernetes.claims.node_bound')}</span>}</>,
      <>{claim.access_modes?.join(', ')}{claim.volume_mode && <span className="minor">{claim.volume_mode}</span>}</>,
    ],
  }
}

export default function ClaimsPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readClaims} label={translate('kubernetes.claims.title')}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(toRow)} />}
  </ClusterSnapshotPanel>
}
