import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import type { IngressRoute } from './schema'

const stateLabels = {
  service_missing: translate('kubernetes.ingresses.service_missing'),
  service_port_missing: translate('kubernetes.ingresses.service_port_missing'),
  external_name: translate('kubernetes.ingresses.external_name'),
  endpoints_unverified: translate('kubernetes.ingresses.endpoints_unverified'),
  no_ready_addresses: translate('kubernetes.ingresses.no_ready_addresses'),
  reported_ready: translate('kubernetes.ingresses.reported_ready'),
}

function routeRow(route: IngressRoute, index: number) {
  const { service, resource } = route
  let backend
  let status
  if (service) {
    backend = <>{service.name}<span className="minor">{service.port_name ?? service.port}</span></>
    status = <>
      {stateLabels[service.state]}
      {service.endpoints && <span className="minor">
        {translate('kubernetes.services.ready_addresses', formatNumber(service.endpoints.ready), formatNumber(service.endpoints.addresses))}
      </span>}
      {!!service.endpoints?.unverified_slices && <span className="minor">
        {translate('kubernetes.services.unverified_slices', formatNumber(service.endpoints.unverified_slices))}
      </span>}
      {service.publish_not_ready_addresses && <span className="minor">{translate('kubernetes.services.publish_unready')}</span>}
    </>
  } else if (resource) {
    backend = <>{resource.name}<span className="minor">{resource.kind}</span></>
    status = translate('kubernetes.ingresses.resource_reference')
  }
  const match = route.default_backend ? translate('kubernetes.ingresses.default_backend') :
    <>{route.host ?? translate('kubernetes.ingresses.any_host')}<span className="minor">{route.path}</span></>
  return { key: String(index), cells: [match, route.path_type, backend, status] }
}

export function IngressRoutes({ routes }: { routes: IngressRoute[] }) {
  return <details>
    <summary>{translate('kubernetes.ingresses.route_count', formatNumber(routes.length))}</summary>
    <ConsoleTable
      columns={[translate('kubernetes.ingresses.routes'), translate('ui.type'),
        translate('kubernetes.ingresses.backend'), translate('kubernetes.ingresses.backend_status')]}
      rows={routes.map(routeRow)} />
  </details>
}
