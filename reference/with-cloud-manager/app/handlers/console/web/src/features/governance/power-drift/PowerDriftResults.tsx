import type { ComponentProps } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { powerLabels, powerObservationSources } from '../../../shared/display/instance-power'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import type { PowerDrift } from './api'

export type InstanceAssetLink = (item: PowerDrift) => Pick<ComponentProps<'a'>, 'href' | 'onClick'>

export function PowerDriftResults({ items, assetLink }: { items: PowerDrift[]; assetLink: InstanceAssetLink }) {
  return <ConsoleTable columns={[
    translate('ui.instance'), translate('ui.provider'), translate('ui.account_and_geographical_area'),
    translate('ui.instance_desired_power'), translate('ui.instance_power_observed'),
    translate('ui.instance_power_observation_source'), translate('ui.observation_time'),
  ]} rows={items.map((item) => ({
    key: JSON.stringify([item.account, item.region, item.id]),
    cells: [
      <><a {...assetLink(item)}>{item.name || item.id}</a>{item.name && <span className="minor">{item.id}</span>}</>,
      providerName(item.provider),
      <>{item.account}<span className="minor">{item.region}</span></>,
      powerLabels[item.desired_state],
      powerLabels[item.observed_state],
      powerObservationSources[item.source],
      timestamp(item.observed_at),
    ],
  }))} />
}
