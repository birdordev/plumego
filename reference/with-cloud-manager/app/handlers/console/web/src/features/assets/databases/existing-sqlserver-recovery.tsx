import { useState } from 'react'
import { recoveryDatabaseNames } from '../../../shared/api/database-recovery'
import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { AssetLookup } from '../AssetLookup'
import type { Asset } from '../types'
import { restoreSource, type DatabaseRecoverySource } from './recovery-source'

export function supportsExistingSQLServerRecovery(asset: Asset) {
  return asset.provider === 'tencent-cvm' && asset.database_instance?.product === 'tencent-sqlserver' &&
    asset.database_instance.engine === 'sqlserver' && /^mssql-[a-z0-9]{1,122}$/.test(asset.id)
}

export function showExistingSQLServerRecovery(asset: Asset, source: DatabaseRecoverySource) {
  openDetail(translate('ui.sqlserver_recovery_existing_title'), (stamp, signal) =>
    <ExistingSQLServerRecovery asset={asset} source={source} stamp={stamp} signal={signal} />)
}

function ExistingSQLServerRecovery({ asset, source, stamp, signal }: {
  asset: Asset
  source: DatabaseRecoverySource
  stamp: number
  signal: AbortSignal
}) {
  const [destination, verifyDestination] = useState<Asset>()
  const [selected, setSelected] = useState(false)
  return <>
    <p>{asset.name || asset.id} · {asset.account} / {asset.region}</p>
    {source.kind === 'backup' && <dl><dt>{translate('ui.backup_id')}</dt><dd>{source.id}</dd></dl>}
    <p className="hint">{translate('ui.sqlserver_recovery_existing_hint')}</p>
    <OperationForm stamp={stamp} target={projectURL() + '/databases/recover'} revision={asset.ownership_revision}
      submitLabel={translate('ui.submission_of_a_request_for_reinstatement')} payload={(form) => {
        if (!destination || destination.id === asset.id || destination.id !== formText(form, 'destination_id') ||
            !supportsExistingSQLServerRecovery(destination) || !asset.database_instance?.version ||
            destination.database_instance?.version !== asset.database_instance.version) {
          throw new Error(translate('ui.sqlserver_recovery_verify_destination'))
        }
        const names = selected ?
          recoveryDatabaseNames.safeParse(formText(form, 'database_names').split(/\r?\n/).map((name) => name.trim())) : undefined
        if (names && !names.success) throw new Error(translate('ui.sqlserver_recovery_invalid_names'))
        return { account: asset.account, region: asset.region, source_id: asset.id, engine: 'sqlserver',
          ...restoreSource(source, form, '1'), destination_id: destination.id, destination_revision: destination.ownership_revision,
          database_names: names?.data }
      }}>
      {source.kind === 'time' && <label>{translate('ui.recovery_time_utc')}<input name="time" type="datetime-local" required step="1" /></label>}
      <label>{translate('ui.sqlserver_recovery_database_scope')}
        <select value={selected ? 'selected' : 'all'} onChange={(event) => setSelected(event.target.value === 'selected')}>
          <option value="all">{translate('ui.sqlserver_recovery_all_databases')}</option>
          <option value="selected">{translate('ui.sqlserver_recovery_selected_databases')}</option>
        </select>
      </label>
      {selected && <label>{translate('ui.sqlserver_recovery_database_names')}
        <textarea name="database_names" rows={3} required placeholder={translate('ui.sqlserver_recovery_database_names_hint')} />
      </label>}
      <AssetLookup asset={asset} label={translate('ui.sqlserver_recovery_existing_target')} field="destination_id"
        kind="database-instance" stamp={stamp} signal={signal} onVerified={verifyDestination} />
    </OperationForm>
  </>
}
