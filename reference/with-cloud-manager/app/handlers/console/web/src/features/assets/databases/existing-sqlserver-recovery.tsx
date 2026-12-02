import { useState } from 'react'
import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { AssetLookup } from '../AssetLookup'
import type { Asset } from '../types'

export function showExistingSQLServerRecovery(asset: Asset, backupID: string, observedAt: string) {
  openDetail(translate('ui.sqlserver_recovery_existing_title'), (stamp, signal) =>
    <ExistingSQLServerRecovery asset={asset} backupID={backupID} observedAt={observedAt} stamp={stamp} signal={signal} />)
}

function ExistingSQLServerRecovery({ asset, backupID, observedAt, stamp, signal }: {
  asset: Asset
  backupID: string
  observedAt: string
  stamp: number
  signal: AbortSignal
}) {
  const [destination, verifyDestination] = useState<Asset>()
  return <>
    <p>{asset.name || asset.id} · {asset.account} / {asset.region}</p>
    <dl><dt>{translate('ui.backup_id')}</dt><dd>{backupID}</dd></dl>
    <p className="hint">{translate('ui.sqlserver_recovery_existing_hint')}</p>
    <OperationForm stamp={stamp} target={projectURL() + '/databases/recover'} revision={asset.ownership_revision}
      submitLabel={translate('ui.submission_of_a_request_for_reinstatement')} payload={(form) => {
        if (!destination || destination.id === asset.id || destination.id !== formText(form, 'destination_id') ||
            destination.provider !== asset.provider || destination.database_instance?.product !== 'tencent-sqlserver' ||
            destination.database_instance.engine !== 'sqlserver' || !asset.database_instance?.version ||
            destination.database_instance.version !== asset.database_instance.version) {
          throw new Error(translate('ui.sqlserver_recovery_verify_destination'))
        }
        return { account: asset.account, region: asset.region, source_id: asset.id, engine: 'sqlserver',
          backup_id: backupID, observed_at: observedAt, destination_id: destination.id, destination_revision: destination.ownership_revision }
      }}>
      <AssetLookup asset={asset} label={translate('ui.sqlserver_recovery_existing_target')} field="destination_id"
        kind="database-instance" stamp={stamp} signal={signal} onVerified={verifyDestination} />
    </OperationForm>
  </>
}
