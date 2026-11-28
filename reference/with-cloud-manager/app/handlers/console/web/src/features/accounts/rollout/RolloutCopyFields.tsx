import { translate } from '../../../shared/i18n/runtime'
import { rolloutPeerAccountLength, rolloutValueLength } from './schema'

export type CopyFields = { direction: string; account: string; region: string }

export const copyDirectionLabels = {
  source: translate('ui.rollout_copy_source'),
  destination: translate('ui.rollout_copy_destination'),
}

export function RolloutCopyFields({ value, onChange }: { value: CopyFields; onChange: (next: CopyFields) => void }) {
  return <>
    <label>{translate('ui.rollout_copy_direction')}<select value={value.direction}
      onChange={(event) => onChange({ ...value, direction: event.target.value })}>
      <option value="">{translate('ui.rollout_copy_legacy')}</option>
      <option value="source">{copyDirectionLabels.source}</option>
      <option value="destination">{copyDirectionLabels.destination}</option>
    </select></label>
    {value.direction && <>
      <label>{translate('ui.rollout_peer_account')}<input value={value.account} autoComplete="off" maxLength={rolloutPeerAccountLength}
        onChange={(event) => onChange({ ...value, account: event.target.value })} required /></label>
      <label>{translate('ui.rollout_peer_region')}<input value={value.region} autoComplete="off" maxLength={rolloutValueLength}
        onChange={(event) => onChange({ ...value, region: event.target.value })} required /></label>
    </>}
  </>
}
