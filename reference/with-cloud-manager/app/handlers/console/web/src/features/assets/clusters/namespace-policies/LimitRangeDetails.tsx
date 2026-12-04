import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import type { ClusterNamespacePolicy } from './schema'

type LimitRanges = NonNullable<ClusterNamespacePolicy['limit_range']>

const limitColumns = [
  translate('kubernetes.namespace_policies.resource'), translate('kubernetes.namespace_policies.min'),
  translate('kubernetes.namespace_policies.max'), translate('kubernetes.namespace_policies.default'),
  translate('kubernetes.namespace_policies.default_request'), translate('kubernetes.namespace_policies.ratio'),
]

export function LimitRangeDetails({ ranges }: { ranges: LimitRanges }) {
  return ranges.map((range, index) => <section key={index}>
    <h4>{range.type}</h4>
    <ConsoleTable columns={limitColumns} rows={range.resources.map((resource) => ({
      key: resource.resource,
      cells: [resource.resource, resource.min, resource.max, resource.default, resource.default_request, resource.max_limit_request_ratio],
    }))} />
  </section>)
}
