import { formatList } from '../../../shared/display/list'
import { translate } from '../../../shared/i18n/runtime'
import type { LoadBalancerSummaryData } from './summary-schema'

export function LoadBalancerSummary({ product, dns_name, private_addresses }: LoadBalancerSummaryData) {
  return <>
    {product ? <span className="minor">{product}</span> : null}
    {dns_name ? <span className="minor">{dns_name}</span> : null}
    {private_addresses?.length ? <span className="minor">{translate('ui.load_balancer_private_addresses', formatList(private_addresses))}</span> : null}
  </>
}
