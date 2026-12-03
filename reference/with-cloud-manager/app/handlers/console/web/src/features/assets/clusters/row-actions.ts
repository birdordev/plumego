import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showNodePools } from './node-pools/view'
import { showNodes } from './nodes/view'
import { showWorkloads } from './workloads/view'

export const clusterActions: ListAssetActions = (asset, context) =>
  asset.kind === 'kubernetes-cluster' && asset.inventory_state === 'observed'
    ? [
        asset.provider === 'kubernetes-site'
          ? { label: translate('kubernetes.nodes.view'), run: () => showNodes(asset, context.canExecute) }
          : { label: translate('ui.view_node_pool'), run: () => showNodePools(asset) },
        { label: translate('ui.view_task_load'), run: () => showWorkloads(asset, context.canExecute) },
      ]
    : []
