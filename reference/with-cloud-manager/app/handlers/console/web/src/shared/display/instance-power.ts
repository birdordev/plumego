import { translate } from '../i18n/runtime'

export const powerLabels = {
  unset: translate('ui.unconfigured'),
  running: translate('ui.running'),
  stopped: translate('ui.stopped'),
}

export const powerObservationSources = {
  inventory_snapshot: translate('ui.instance_power_inventory'),
  operation_readback: translate('ui.instance_power_readback'),
}
