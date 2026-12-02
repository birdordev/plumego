import { useState } from 'react'
import { recoveryDatabaseNames } from '../../../shared/api/database-recovery'
import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { AssetLookup } from '../AssetLookup'
import type { Asset } from '../types'
import { restoreSQLServerSource, type ExistingSQLServerRecoverySource } from './recovery-source'

export function supportsExistingSQLServerRecovery(asset: Asset) {
  return asset.provider === 'tencent-cvm' && asset.database_instance?.product === 'tencent-sqlserver' &&
    asset.database_instance.engine === 'sqlserver' && /^mssql-[a-z0-9]{1,122}$/.test(asset.id)
}

export function showExistingSQLServerRecovery(asset: Asset, source: ExistingSQLServerRecoverySource) {
  openDetail(translate('ui.sqlserver_recovery_existing_title'), (stamp, signal) =>
    <ExistingSQLServerRecovery asset={asset} source={source} stamp={stamp} signal={signal} />)
}

function ExistingSQLServerRecovery({ asset, source, stamp, signal }: {
  asset: Asset
  source: ExistingSQLServerRecoverySource
  stamp: number
  signal: AbortSignal
}) {
  const [destination, verifyDestination] = useState<Asset>()
  const [selected, setSelected] = useState(false)
  const [targetRegion, setTargetRegion] = useState(asset.region)
  const selectedRegion = targetRegion.trim() || asset.region
  const replicaRegions = (source.kind === 'time' ? [] : source.readyReplicaRegions ?? []).filter((region) => region !== asset.region)
  let hint = translate('ui.sqlserver_recovery_existing_hint')
  if (source.kind === 'time') {
    hint = translate('ui.sqlserver_regional_point_recovery_hint')
  } else if (replicaRegions.length) {
    hint = source.kind === 'file' ? translate('ui.sqlserver_regional_file_recovery_hint') : translate('ui.sqlserver_regional_recovery_hint')
  }
  function changeRegion(region: string) {
    if ((region.trim() || asset.region) !== selectedRegion) verifyDestination(undefined)
    setTargetRegion(region)
  }
  return <>
    <p>{asset.name || asset.id} · {asset.account} / {asset.region}</p>
    {source.kind === 'backup' && <dl><dt>{translate('ui.backup_id')}</dt><dd>{source.id}</dd></dl>}
    {source.kind === 'file' && <dl><dt>{translate('ui.sqlserver_recovery_backup_group')}</dt><dd>{source.group}</dd></dl>}
    <p className="hint">{hint}</p>
    <OperationForm stamp={stamp} target={projectURL() + '/databases/recover'} revision={asset.ownership_revision}
      submitLabel={translate('ui.submission_of_a_request_for_reinstatement')} payload={(form) => {
        if (!destination || destination.id === asset.id || destination.id !== formText(form, 'destination_id') ||
            destination.region !== selectedRegion || destination.account !== asset.account ||
            !supportsExistingSQLServerRecovery(destination) || !asset.database_instance?.version ||
            destination.database_instance?.version !== asset.database_instance.version) {
          throw new Error(translate('ui.sqlserver_recovery_verify_destination'))
        }
        const names = source.kind !== 'file' && selected ?
          recoveryDatabaseNames.safeParse(formText(form, 'database_names').split(/\r?\n/).map((name) => name.trim())) : undefined
        if (names && !names.success) throw new Error(translate('ui.sqlserver_recovery_invalid_names'))
        return { account: asset.account, region: asset.region, source_id: asset.id, engine: 'sqlserver',
          destination_id: destination.id, destination_revision: destination.ownership_revision,
          destination_region: selectedRegion === asset.region ? undefined : selectedRegion,
          database_names: names?.data, ...restoreSQLServerSource(source, form) }
      }}>
      {source.kind === 'time' && <label>{translate('ui.recovery_time_utc')}<input name="time" type="datetime-local" required step="1" /></label>}
      {source.kind === 'file' ? <>
        <label>{translate('ui.sqlserver_recovery_backup_file')}<input name="backup_file_id" inputMode="numeric" maxLength={19} required /></label>
        <label>{translate('ui.sqlserver_recovery_source_name')}<input name="database_names" maxLength={128} required /></label>
      </> : <label>{translate('ui.sqlserver_recovery_database_scope')}
        <select value={selected ? 'selected' : 'all'} onChange={(event) => setSelected(event.target.value === 'selected')}>
          <option value="all">{translate('ui.sqlserver_recovery_all_databases')}</option>
          <option value="selected">{translate('ui.sqlserver_recovery_selected_databases')}</option>
        </select>
      </label>}
      {source.kind !== 'file' && selected && <label>{translate('ui.sqlserver_recovery_database_names')}
        <textarea name="database_names" rows={3} required placeholder={translate('ui.sqlserver_recovery_database_names_hint')} />
      </label>}
      {replicaRegions.length > 0 && <label>{translate('ui.sqlserver_recovery_target_region')}
        <select value={targetRegion} onChange={(event) => changeRegion(event.target.value)}>
          {[asset.region, ...replicaRegions].map((region) => <option key={region} value={region}>{region}</option>)}
        </select>
      </label>}
      {source.kind === 'time' && <label>{translate('ui.sqlserver_recovery_target_region')}
        <input name="destination_region" value={targetRegion} placeholder={asset.region}
          pattern="[a-z][a-z0-9]*(?:-[a-z0-9]+){1,6}" maxLength={63} onChange={(event) => changeRegion(event.target.value)} />
      </label>}
      <AssetLookup key={selectedRegion} asset={{ ...asset, region: selectedRegion }}
        label={translate('ui.sqlserver_recovery_existing_target')} field="destination_id"
        kind="database-instance" stamp={stamp} signal={signal} onVerified={verifyDestination} />
    </OperationForm>
  </>
}
