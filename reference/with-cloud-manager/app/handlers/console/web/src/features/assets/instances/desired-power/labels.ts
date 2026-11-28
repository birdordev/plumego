import { translate } from '../../../../shared/i18n/runtime'
import { powerLabels } from '../../../../shared/display/instance-power'
import type { PowerReport } from './api'

export const observations: Record<PowerReport['observed']['availability'], string> = {
  current: translate('ui.instance_power_observed_current'),
  removed: translate('ui.instance_power_removed'),
  access_unavailable: translate('ui.instance_power_access_unavailable'),
  missing_candidate: translate('ui.instance_power_missing_candidate'),
  stale: translate('ui.instance_power_stale'),
}

export const assessments: Record<PowerReport['assessment'], string> = {
  unconfigured: powerLabels.unset,
  scope_changed: translate('ui.instance_power_scope_changed'),
  removed: observations.removed,
  access_unavailable: observations.access_unavailable,
  missing_candidate: observations.missing_candidate,
  stale: observations.stale,
  awaiting_observation: translate('ui.instance_power_awaiting_observation'),
  unknown_power: translate('ui.instance_power_unknown'),
  aligned: translate('ui.instance_power_aligned'),
  drifted: translate('ui.instance_power_drifted'),
}

