import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

export function showDatabaseBackupRequest(asset: Asset) {
  const target = projectURL() + '/databases/backups'
  openDetail(translate('ui.database_manual_backup'), (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.database_manual_backup_hint')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.database_manual_backup_submit')}
      payload={() => ({ account: asset.account, region: asset.region, asset_id: asset.id })} />
  </>)
}
