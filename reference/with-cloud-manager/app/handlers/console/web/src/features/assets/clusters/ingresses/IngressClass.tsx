import { translate } from '@/shared/i18n/runtime'
import type { ClusterIngress } from './schema'

export function IngressClass({ ingress }: { ingress: ClusterIngress }) {
  const observation = ingress.class_observation
  return <>
    {ingress.class_name}
    {observation?.state === 'missing' && <span className="minor">{translate('kubernetes.ingresses.class_missing')}</span>}
    {observation?.state === 'resolved' && <>
      <span className="minor">{observation.controller}</span>
      {observation.default && <span className="minor">{translate('kubernetes.ingresses.class_default')}</span>}
      {observation.parameters_scope === 'Cluster' && <span className="minor">{translate('kubernetes.ingresses.class_cluster_parameters')}</span>}
      {observation.parameters_scope === 'Namespace' && <span className="minor">{translate('kubernetes.ingresses.class_namespace_parameters')}</span>}
    </>}
  </>
}
