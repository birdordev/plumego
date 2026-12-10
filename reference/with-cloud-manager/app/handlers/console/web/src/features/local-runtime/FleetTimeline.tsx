import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from './format'
import type { FleetLayer, FleetSample, FleetState } from './fleet-schema'

export const fleetLayers: Record<FleetLayer, string> = {
  api: translate('fleet.api'), power: translate('fleet.power'), hardware: translate('fleet.hardware'), host: translate('fleet.host'),
  service: translate('fleet.service'), node: translate('fleet.node'), etcd: translate('fleet.etcd'),
}

export const fleetStates: Record<FleetState, string> = {
  ready: translate('fleet.ready'), not_ready: translate('fleet.not_ready'), unknown: translate('ui.unknown'),
  on: translate('fleet.on'), off: translate('fleet.off'), ok: translate('fleet.ok'), warning: translate('fleet.warning'), critical: translate('fleet.critical'),
  reachable: translate('fleet.reachable'), unreachable: translate('fleet.unreachable'), active: translate('fleet.active'), inactive: translate('fleet.inactive'),
  failed: translate('fleet.failed'), activating: translate('fleet.activating'), deactivating: translate('fleet.deactivating'),
  cordoned: translate('fleet.cordoned'), identity_mismatch: translate('fleet.identity_mismatch'),
}

export function stateLabel(state?: FleetState) {
  return fleetStates[state ?? 'unknown']
}

export function FleetTimeline({ items }: { items: Array<{ name: string, sample: FleetSample }> }) {
  const events = items.flatMap(({ name, sample }) => (sample.timeline ?? []).map((event) => ({ name, ...event })))
    .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
  if (events.length === 0) return null
  return <details>
    <summary>{translate('fleet.timeline')}</summary>
    <ConsoleTable columns={[translate('ui.name'), translate('fleet.layer'), translate('ui.status'), translate('fleet.observed')]}
      rows={events.map((event, index) => ({
        key: `${event.name}:${event.layer}:${event.at}:${index}`,
        cells: [event.name, fleetLayers[event.layer], stateLabel(event.state), dateText(event.at)],
      }))} />
  </details>
}
