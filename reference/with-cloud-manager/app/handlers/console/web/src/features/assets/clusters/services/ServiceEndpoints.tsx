import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import type { ClusterService } from './schema'

export function ServiceEndpoints({ service }: { service: ClusterService }) {
  const endpoints = service.endpoints
  if (!endpoints) return null

  return <>
    {translate('kubernetes.services.ready_addresses', formatNumber(endpoints.ready), formatNumber(endpoints.addresses))}
    {endpoints.terminating > 0 && <span className="minor">
      {translate('kubernetes.services.terminating', formatNumber(endpoints.terminating))}
    </span>}
    {endpoints.unverified_slices > 0 && <span className="minor">
      {translate('kubernetes.services.unverified_slices', formatNumber(endpoints.unverified_slices))}
    </span>}
    {service.publish_not_ready_addresses && <span className="minor">{translate('kubernetes.services.publish_unready')}</span>}
  </>
}
