import { translate } from '../../../shared/i18n/runtime'
import { useRef } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { grantPurposes } from '../labels'
import { projectURL } from '../../session/project'
import { showNativeGrant } from '../access/detail'
import { SerialKeyField } from '../SerialKeyField'
import { readNativeConsoleAvailability, requestGrant } from './api'

type InstanceTarget = {
  id: string
  name: string
  account: string
  region: string
  ownership_revision: number
}

export function showNativeRequest(asset: InstanceTarget, serial: boolean) {
  const target = projectURL() + '/console-grants'
  openDetail(translate('ui.application_for_primary_console'), (stamp, signal) => serial
    ? <GrantRequestForm asset={asset} serial target={target} stamp={stamp} />
    : <VNCRequestPanel asset={asset} target={target} stamp={stamp} signal={signal} />)
}

function VNCRequestPanel({ asset, target, stamp, signal }:
  { asset: InstanceTarget; target: string; stamp: number; signal: AbortSignal }) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region, asset_id: asset.id })
  const availability = useResourceRead(target + '/availability?' + query, readNativeConsoleAvailability, signal)
  if (availability.state === 'loading') return <p role="status">{translate('ui.checking_access_to_console')}</p>
  if (availability.state === 'error') return <p role="alert">{requestErrorMessage(availability.error)}</p>
  if (availability.data.ownership_revision !== asset.ownership_revision) {
    return <p role="alert">{translate('ui.the_attribution_of_instances_has_changed_and_please_update_the_li')}</p>
  }
  return <GrantRequestForm asset={asset} serial={false} target={target} stamp={stamp} />
}

function GrantRequestForm({ asset, serial, target, stamp }:
  { asset: InstanceTarget; serial: boolean; target: string; stamp: number }) {
  const attempts = useRef<Map<string, string>>(undefined)
  return <>
    <p>{asset.name || asset.id}</p>
    <DetailForm stamp={stamp} submitLabel={translate('ui.submission_of_requests_for_visits')} onSubmit={(data) => {
      const body = JSON.stringify({ account: asset.account, region: asset.region, asset_id: asset.id,
        purpose: formText(data, 'purpose'), ssh_public_key: serial ? formText(data, 'ssh_public_key').trim() : undefined })
      const keys = attempts.current ??= new Map()
      const key = keys.get(body) ?? crypto.randomUUID()
      keys.set(body, key)
      return requestGrant(target, asset.ownership_revision, key, body)
    }} onSaved={(receipt) => showNativeGrant(receipt.id)}>
      <label>{translate('ui.use')}<select name="purpose">
        {Object.entries(grantPurposes).map(([value, title]) => <option key={value} value={value}>{title}</option>)}
      </select></label>
      {serial ? <SerialKeyField /> : null}
    </DetailForm>
  </>
}
