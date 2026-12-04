import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import type { BareMetalHardware } from './hardware-schema'

type ChassisHealth = NonNullable<BareMetalHardware['chassis_health']>
type ComponentHealth = ChassisHealth['fans']

function componentText(label: string, component: ComponentHealth): string | undefined {
  if (!component) return
  const unknown = component.count - component.healthy - component.warning - component.critical
  return translate('redfish.chassis.components', label, formatNumber(component.reporting_chassis),
    formatNumber(component.count), formatNumber(component.healthy), formatNumber(component.warning),
    formatNumber(component.critical), formatNumber(unknown))
}

export function bareMetalChassisText(chassis: ChassisHealth | undefined): string | undefined {
  if (!chassis) return
  const temperatures = chassis.temperature_sensors
  return [
    translate('redfish.chassis.coverage', formatNumber(chassis.verified_chassis), formatNumber(chassis.unverified_chassis)),
    componentText(translate('redfish.chassis.fans'), chassis.fans),
    componentText(translate('redfish.chassis.power_supplies'), chassis.power_supplies),
    componentText(translate('redfish.temperature.sensors'), temperatures),
    temperatures?.max_celsius === undefined ? undefined
      : translate('redfish.temperature.maximum', formatNumber(temperatures.max_celsius), formatNumber(temperatures.measured)),
    temperatures?.unclassified ? translate('redfish.temperature.unclassified', formatNumber(temperatures.unclassified)) : undefined,
  ].filter(Boolean).join(' · ')
}
