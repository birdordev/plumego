import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { IngressClass } from './IngressClass'
import { IngressRoutes } from './IngressRoutes'
import { ingressPageSchema, type ClusterIngress } from './schema'

const readIngresses = clusterSnapshotReader('ingresses', ingressPageSchema)

function ingressRow(ingress: ClusterIngress) {
  return {
    key: ingress.uid,
    cells: [
      <>{ingress.name}<span className="minor">{ingress.namespace}</span></>,
      <IngressClass ingress={ingress} />,
      ingress.tls_configured ? <>
        {translate('kubernetes.ingresses.tls')}
        {!!ingress.tls_hosts?.length && <span className="minor">{ingress.tls_hosts.join(', ')}</span>}
      </> : translate('kubernetes.ingresses.no_tls'),
      formatNumber(ingress.load_balancer_ingress_count),
      <IngressRoutes routes={ingress.routes} />,
    ],
  }
}

export default function IngressesPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readIngresses} label={translate('kubernetes.ingresses.title')}>
    {(items) => <ConsoleTable columns={[translate('ui.name'), translate('kubernetes.ingresses.class'), translate('kubernetes.ingresses.tls_column'),
      translate('kubernetes.ingresses.published'), translate('kubernetes.ingresses.routes')]} rows={items.map(ingressRow)} />}
  </ClusterSnapshotPanel>
}
