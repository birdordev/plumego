import { useState } from 'react'
import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { AssetLookup } from '../AssetLookup'
import type { Asset } from '../types'
import { ClassicRecoverySources } from './ClassicRecoverySources'
import { HuaweiRecoveryModeFields } from './HuaweiRecoveryModeFields'

const fields = [
  ['vpc_id', translate('ui.cache_recovery_vpc')],
  ['subnet_id', translate('ui.cache_recovery_subnet')], ['zone', translate('ui.availability_zone')],
] as const

export type CacheRecoveryFormOptions = {
  destinationRequired?: boolean
  backupOperationSupported?: boolean
  securityGroupRequired?: boolean
  intro?: string
  note?: string
}

export function showCacheRecoveryRequest(asset: Asset, options: CacheRecoveryFormOptions, backupID = '') {
  openDetail(translate('ui.cache_recovery_title'), (stamp, signal) =>
    <RecoveryForm asset={asset} options={options} backupID={backupID} stamp={stamp} signal={signal} />)
}

function RecoveryForm({ asset, options, backupID, stamp, signal }: {
  asset: Asset
  options: CacheRecoveryFormOptions
  backupID: string
  stamp: number
  signal: AbortSignal
}) {
  const { destinationRequired, backupOperationSupported, securityGroupRequired, intro, note } = options
  const [destination, setDestination] = useState<Asset>()
  const [byOperation, setByOperation] = useState(false)
  const [backup, setBackup] = useState(backupID)
  const backupField = byOperation ? 'backup_operation_id' : 'backup_id'
  const placementFields = securityGroupRequired ? [...fields, ['security_group_id', translate('ui.cache_recovery_group')] as const] : fields
  return <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{intro || translate('ui.cache_recovery_hint')}</p>
    {note && <p>{note}</p>}
    <OperationForm stamp={stamp} target={projectURL() + '/caches/recover'} revision={asset.ownership_revision}
      submitLabel={translate('ui.cache_recovery_title')} payload={(data) => {
        const placement = Object.fromEntries(placementFields.map(([name]) => [name, String(data.get(name) ?? '').trim()]))
        const source = {
          account: asset.account, region: asset.region, source_id: asset.id,
          [backupField]: String(data.get(backupField) ?? '').trim(), ...placement,
        }
        if (!destinationRequired) return { ...source, name: String(data.get('name') ?? '').trim() }
        if (!destination || destination.id === asset.id || destination.id !== String(data.get('destination_id') ?? '').trim() ||
          destination.provider !== asset.provider || destination.cache_instance?.engine !== 'redis') {
          throw new Error(translate('ui.cache_recovery_verify_destination'))
        }
        const mode = data.get('destination_mode')
        return { ...source, name: destination.name, destination_id: destination.id, destination_revision: destination.ownership_revision,
          ...(mode ? { destination_mode: mode } : {}), ...(mode === 'proxy' && data.has('proxy_multi_db') ? { proxy_multi_db: true } : {}),
        }
      }}>
      {backupOperationSupported && <label>{translate('ui.cache_recovery_backup_source')}
        <select value={byOperation ? 'operation' : 'id'} onChange={(event) => {
          setByOperation(event.currentTarget.value === 'operation')
          setBackup('')
        }}>
          <option value="id">{translate('ui.backup_id')}</option>
          <option value="operation">{translate('ui.cache_recovery_backup_operation')}</option>
        </select>
      </label>}
      {byOperation && <ClassicRecoverySources asset={asset} signal={signal} onSelect={setBackup} />}
      <label>{byOperation ? translate('ui.cache_recovery_backup_operation') : translate('ui.backup_id')}
        <input key={backupField} name={backupField} required maxLength={byOperation ? 26 : 128}
          pattern={byOperation ? '[A-Z2-7]{26}' : undefined} value={backup} onChange={(event) => setBackup(event.currentTarget.value)} />
      </label>
      {destinationRequired
        ? <><AssetLookup asset={asset} label={translate('ui.cache_recovery_target')} field="destination_id"
            kind="cache-instance" stamp={stamp} signal={signal} onVerified={setDestination} /><HuaweiRecoveryModeFields /></>
        : <label>{translate('ui.instance_name')}<input name="name" required maxLength={128} /></label>}
      {placementFields.map(([name, label]) => <label key={name}>{label}<input name={name} required maxLength={128} /></label>)}
    </OperationForm>
  </>
}
