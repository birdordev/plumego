import { formatNumber } from '../../../../shared/display/number'
import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { ServiceEndpoints } from './ServiceEndpoints'
import { servicePageSchema, type ClusterService } from './schema'

const readServices = clusterSnapshotReader('services', servicePageSchema)

const columns = [
  translate('ui.name'), translate('ui.namespace'), translate('kubernetes.services.type'),
  translate('kubernetes.services.ports'), translate('kubernetes.services.backends'),
]

function serviceRow(service: ClusterService) {
  return {
    key: service.uid,
    cells: [
      service.name,
      service.namespace,
      <>
        {service.type}
        {service.headless && <span className="minor">{translate('kubernetes.services.headless')}</span>}
        {service.external_ip_count > 0 && <span className="minor">
          {translate('kubernetes.services.external_ip_count', formatNumber(service.external_ip_count))}
        </span>}
        {service.load_balancer_ingress_count > 0 && <span className="minor">
          {translate('kubernetes.services.ingress_count', formatNumber(service.load_balancer_ingress_count))}
        </span>}
      </>,
      service.ports?.map((port) => <div key={port.protocol + ':' + port.port}>
        {translate('kubernetes.services.port', port.protocol, String(port.port))}
        {port.node_port && <span className="minor">{translate('kubernetes.services.node_port', String(port.node_port))}</span>}
      </div>),
      service.endpoints && <ServiceEndpoints service={service} />,
    ],
  }
}

export default function ServicesPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readServices} label={translate('kubernetes.services.title')}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(serviceRow)} />}
  </ClusterSnapshotPanel>
}
