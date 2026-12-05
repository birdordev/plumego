import { translate } from '@/shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showClaims } from './claims/view'
import { showIngresses } from './ingresses/view'
import { showNamespacePolicies } from './namespace-policies/view'
import { showNetworkPolicies } from './network-policies/view'
import { showNodePools } from './node-pools/view'
import { showNodes } from './nodes/view'
import { showServices } from './services/view'
import { showStorageClasses } from './storage-classes/view'
import { showVolumeSnapshots } from './volume-snapshots/view'
import { showWorkloadPolicies } from './workload-policies/view'
import { showWorkloads } from './workloads/view'

export const clusterActions: ListAssetActions = (asset, context) =>
  asset.kind === 'kubernetes-cluster' && asset.inventory_state === 'observed'
    ? [
        asset.provider === 'kubernetes-site'
          ? { label: translate('kubernetes.nodes.view'), run: () => showNodes(asset, context.canExecute) }
          : { label: translate('ui.view_node_pool'), run: () => showNodePools(asset) },
        ...(asset.provider === 'kubernetes-site'
          ? [
              { label: translate('kubernetes.claims.view'), run: () => showClaims(asset) },
              { label: translate('kubernetes.storage_classes.view'), run: () => showStorageClasses(asset) },
              { label: translate('kubernetes.volume_snapshots.view'), run: () => showVolumeSnapshots(asset) },
              { label: translate('kubernetes.services.view'), run: () => showServices(asset) },
              { label: translate('kubernetes.ingresses.view'), run: () => showIngresses(asset) },
              { label: translate('kubernetes.namespace_policies.view'), run: () => showNamespacePolicies(asset) },
              { label: translate('kubernetes.workload_policies.view'), run: () => showWorkloadPolicies(asset) },
              { label: translate('kubernetes.network_policies.view'), run: () => showNetworkPolicies(asset) },
            ]
          : []),
        { label: translate('ui.view_task_load'), run: () => showWorkloads(asset, context.canExecute) },
      ]
    : []
