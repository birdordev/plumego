import { translate } from '../../../shared/i18n/runtime'

export const ownershipLabels = new Map([
  ['pending', translate('ui.asset_ownership_pending')],
  ['manual', translate('ui.asset_ownership_manual')],
  ['remote_project', translate('ui.asset_ownership_remote_project')],
  ['tag_rule', translate('ui.asset_ownership_tag_rule')],
  ['account', translate('ui.asset_ownership_account')],
  ['security_group', translate('ui.asset_ownership_security_group')],
  ['source_volume', translate('ui.asset_ownership_source_volume')],
])

export const ownershipOptions = [['', translate('ui.asset_ownership_all_sources')], ...ownershipLabels] as const
