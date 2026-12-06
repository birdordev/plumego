import { translate } from '@/shared/i18n/runtime'
import { timestamp } from '@/shared/display/time'
import { statuses } from '@/shared/display/status-labels'
import { kinds } from '@/features/assets/labels'
import { bareMetalHardwareText } from '@/features/assets/bare-metal/BareMetalHardwareSummary'
import { volumeSummaryText } from '@/features/assets/volumes/VolumeSummary'
import type { AssetHistoryPage, AssetTopologyPage } from './schema'

const changes: Readonly<Record<string, string>> = {
  discovered: translate('ui.new_discoveries'), changed: translate('ui.update'), missing_candidate: translate('ui.missing_pending_confirmation'), rediscovered: translate('ui.rediscover'), removed: translate('ui.confirm_remove'),
}

export function AssetHistory({ page }: { page: AssetHistoryPage }) {
  if (!page.items.length) return <p>{translate('ui.no_matching_asset_changes')}</p>
  return <div className="table-scroll"><table>
    <thead><tr><th scope="col">{translate('ui.time')}</th><th scope="col">{translate('ui.events')}</th><th scope="col">{translate('ui.assets')}</th><th scope="col">{translate('ui.status')}</th></tr></thead>
    <tbody>{page.items.map((row, index) => {
      const before = volumeSummaryText(row.previous_volume)
      const after = volumeSummaryText(row.volume)
      const volume = before && before !== after ? translate('ui.inventory_value_change', before, after || translate('ui.organisation')) : after
      const previousHardware = bareMetalHardwareText(row.previous_bare_metal, true)
      const currentHardware = bareMetalHardwareText(row.bare_metal, true)
      const hardware = previousHardware && previousHardware !== currentHardware
        ? translate('ui.inventory_value_change', previousHardware, currentHardware || translate('ui.no_specification_at_this_time')) : currentHardware
      const type = row.previous_instance_type && row.previous_instance_type !== row.instance_type
        ? translate('ui.inventory_value_change', row.previous_instance_type, row.instance_type || translate('ui.no_specification_at_this_time')) : row.instance_type
      return <tr key={JSON.stringify([row.account, row.region, row.kind, row.asset_id, row.occurred_at, index])}>
        <td>{timestamp(row.occurred_at)}</td>
        <td>{changes[row.action] ?? row.action}</td>
        <td>{row.previous_name && row.previous_name !== row.name
          ? translate('ui.inventory_value_change', row.previous_name, row.name || row.asset_id) : row.name || row.asset_id}
          <div className="minor">{translate('ui.inventory_asset_reference', row.account, row.region || translate('ui.global'), row.asset_id)}</div>
          {volume ? <div className="minor">{volume}</div> : null}
          {hardware ? <div className="minor">{hardware}</div> : null}
          {type ? <div className="minor">{type}</div> : null}</td>
        <td>{row.previous_status && row.previous_status !== row.status
          ? translate('ui.inventory_value_change', statuses[row.previous_status] ?? row.previous_status, (statuses[row.status] ?? row.status) || '—') : (statuses[row.status] ?? row.status) || '—'}</td>
      </tr>
    })}</tbody>
  </table></div>
}

const relations: Readonly<Record<string, string>> = {
  uses_volume: translate('ui.use_disk'), attached_to: translate('ui.mount_to'), uses_image: translate('ui.use_image'), in_network: translate('ui.network_to_which_it_belongs'),
  in_subnet: translate('ui.subnets_owned_by'), uses_security_group: translate('ui.use_security_group'),
}

export function AssetTopology({ page }: { page: AssetTopologyPage }) {
  if (!page.nodes.length) return <p>{translate('ui.no_matching_assets')}</p>
  return <ul>{page.nodes.map(({ asset, links }) => <li key={JSON.stringify([asset.account, asset.region, asset.kind, asset.id])}>
    <strong>{asset.name || asset.id}</strong>
    <div className="minor">{translate('ui.inventory_asset_reference', asset.account, asset.region || translate('ui.global'), asset.id)}</div>
    {links.length ? <ul>{links.map((link) => <li key={JSON.stringify([link.kind, link.id, link.relation])}>
      {relations[link.relation] ?? link.relation} · {kinds[link.kind] ?? link.kind} · {link.name || link.id}
      {link.name && link.name !== link.id ? <span className="minor">{link.id}</span> : null}
    </li>)}</ul> : <p>{translate('ui.no_visible_associated_resources_were_observed')}</p>}
  </li>)}</ul>
}
