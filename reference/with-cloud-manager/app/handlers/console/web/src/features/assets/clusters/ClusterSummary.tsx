import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import type { z } from 'zod'
import type { clusterSchema } from './schema'

const products: Record<string, string> = {
  'tencent-tke': 'TKE',
  'alibaba-ack': 'ACK',
  'huawei-cce': 'CCE',
  'kubernetes-site': translate('provider.kubernetes_site'),
}

export function ClusterSummary({ cluster }: { cluster: z.infer<typeof clusterSchema> }) {
  const fields = [products[cluster.product] ?? cluster.product, cluster.cluster_type, cluster.version]
  if (cluster.node_count !== undefined) fields.push(translate('ui.cluster_node_count', formatNumber(cluster.node_count)))
  return <span className="minor">{fields.filter(Boolean).join(' · ')}</span>
}
