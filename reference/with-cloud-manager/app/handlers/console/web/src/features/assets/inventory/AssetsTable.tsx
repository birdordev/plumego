import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { StateBadge } from '../../../shared/components/RowAction'
import { providerName } from '../../../shared/display/providers'
import { inventoryStates, kinds, resourceStates } from '../labels'
import { AssetActions } from './AssetActions'
import { AssetSummary } from './AssetSummary'
import { assetActions } from './asset-actions'
import { InstanceSelection } from '../instances/InstanceSelection'
import { ownershipLabels } from '../ownership/labels'
import type { AssetActionContext } from '../row-action'
import { assetKey, type Asset } from '../types'

export function AssetsTable({ items, editable, ...access }: { items: readonly Asset[]; editable: boolean } & Omit<AssetActionContext, 'canExecute'>) {
  const actionsByRow = items.map((item) => assetActions(item, { ...access, canExecute: editable }))
  const withActions = actionsByRow.some((actions) => actions.length > 0)
  const columns = [...(editable ? [translate('ui.selection')] : []), translate('ui.resources'), translate('ui.type'), translate('ui.account_geographical'), translate('ui.status'), translate('ui.asset_ownership'),
    ...(withActions ? [translate('ui.operation')] : [])]
  const rows = items.map((item, index) => ({
    key: assetKey(item),
    cells: [
      ...(editable ? [item.kind === 'instance' && item.provider !== 'vmware-vsphere' ? <InstanceSelection asset={item} /> : '—'] : []),
      <AssetSummary asset={item} />,
      kinds[item.kind as keyof typeof kinds] || item.kind,
      <div className="asset-location">{item.account}{item.region && ' / ' + item.region}
        <span className="minor">{providerName(item.provider)}</span></div>,
      <StateBadge status={item.inventory_state === 'observed' ? item.status.toLowerCase() : item.inventory_state}
        label={inventoryStates[item.inventory_state] ?? resourceStates[item.status.toLowerCase()] ?? item.status} />,
      <div className="asset-location">
        <span>{ownershipLabels.get(item.ownership_source ?? '') ?? '—'}</span>
        {item.project && <span className="minor">{translate('ui.asset_ownership_summary', item.project, item.ownership_revision)}</span>}
      </div>,
      ...(withActions ? [<AssetActions actions={actionsByRow[index]} />] : []),
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
