import { translate } from '../../../shared/i18n/runtime'
export const reasons: Readonly<Partial<Record<string, string>>> = {
  ready: translate('ui.admissibility'),
  stale: translate('ui.instance_version_changed'),
  volume_stale: translate('ui.volume_version_changed'),
  protected: translate('ui.protected_by_delete'),
  busy: translate('ui.active_operation'),
  unavailable: translate('ui.resources_are_not_accessible'),
  rollout_blocked: translate('ui.batch_rollout_blocked'),
  unsupported_parameters: translate('ui.the_manufacturer_does_not_support_these_parameters'),
}
