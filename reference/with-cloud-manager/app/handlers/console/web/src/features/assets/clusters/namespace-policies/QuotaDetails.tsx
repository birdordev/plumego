import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import type { ClusterNamespacePolicy } from './schema'

type Quota = NonNullable<ClusterNamespacePolicy['quota']>

const quotaStates = {
  limit_pending: translate('kubernetes.namespace_policies.limit_pending'),
  usage_unreported: translate('kubernetes.namespace_policies.usage_unreported'),
  within_limit: translate('kubernetes.namespace_policies.within_limit'),
  at_limit: translate('kubernetes.namespace_policies.at_limit'),
  over_limit: translate('kubernetes.namespace_policies.over_limit'),
}

const quotaColumns = [
  translate('kubernetes.namespace_policies.resource'), translate('kubernetes.namespace_policies.configured'),
  translate('kubernetes.namespace_policies.hard'), translate('kubernetes.namespace_policies.used'),
  translate('kubernetes.namespace_policies.state'),
]

export function QuotaDetails({ quota }: { quota: Quota }) {
  const terms = [
    ...(quota.scopes ?? []),
    ...(quota.scope_selector ?? []).map((entry) => [entry.scope, entry.operator, ...(entry.values ?? [])].join(' ')),
  ]
  return <>
    {terms.length > 0 && <div>
      <b>{translate('kubernetes.namespace_policies.scope')}</b>
      <ul>{terms.map((term, index) => <li key={index}>{term}</li>)}</ul>
    </div>}
    <ConsoleTable columns={quotaColumns} rows={quota.resources.map((resource) => ({
      key: resource.resource,
      cells: [resource.resource, resource.configured, resource.hard, resource.used, quotaStates[resource.state]],
    }))} />
  </>
}
