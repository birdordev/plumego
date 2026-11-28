import type { DetailField } from '../../../../shared/components/DetailFields'
import { powerLabels, powerObservationSources } from '../../../../shared/display/instance-power'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import type { OperationDetail } from '../schema'

export function powerCorrectionFields(operation: OperationDetail): DetailField[] {
  const intent = operation.power_correction_intent
  if (!intent) return []
  return [
    [translate('ui.instance_desired_power'), powerLabels[intent.desired_state]],
    [translate('ui.instance_power_observed'), powerLabels[intent.observed_state]],
    [translate('ui.instance_power_observation_source'), powerObservationSources[intent.source]],
    [translate('ui.observation_time'), timestamp(intent.observed_at)],
    [translate('ui.version_5f76b2bf'), intent.desired_revision],
  ]
}
