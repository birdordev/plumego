import { translate } from '@/shared/i18n/runtime'

type HardwareAlertLabels = Readonly<{ title: string; warning: string; critical: string; restored: string }>

const hardwareAlerts = {
  bare_metal_health: {
    title: translate('ui.bare_metal_health_alert'),
    warning: translate('ui.bare_metal_health_warning'),
    critical: translate('ui.bare_metal_health_critical'),
    restored: translate('ui.bare_metal_health_restored'),
  },
  bare_metal_storage_health: {
    title: translate('ui.bare_metal_storage_health_alert'),
    warning: translate('ui.bare_metal_storage_health_warning'),
    critical: translate('ui.bare_metal_storage_health_critical'),
    restored: translate('ui.bare_metal_storage_health_restored'),
  },
  bare_metal_fan_health: {
    title: translate('ui.bare_metal_fan_health_alert'),
    warning: translate('ui.bare_metal_fan_health_warning'),
    critical: translate('ui.bare_metal_fan_health_critical'),
    restored: translate('ui.bare_metal_fan_health_restored'),
  },
  bare_metal_power_supply_health: {
    title: translate('ui.bare_metal_power_supply_health_alert'),
    warning: translate('ui.bare_metal_power_supply_health_warning'),
    critical: translate('ui.bare_metal_power_supply_health_critical'),
    restored: translate('ui.bare_metal_power_supply_health_restored'),
  },
  bare_metal_temperature_health: {
    title: translate('redfish.temperature.alert_title'),
    warning: translate('redfish.temperature.alert_warning'),
    critical: translate('redfish.temperature.alert_critical'),
    restored: translate('redfish.temperature.alert_restored'),
  },
  bare_metal_memory_health: {
    title: translate('redfish.memory.alert_title'),
    warning: translate('redfish.memory.alert_warning'),
    critical: translate('redfish.memory.alert_critical'),
    restored: translate('redfish.memory.alert_restored'),
  },
  bare_metal_processor_health: {
    title: translate('redfish.processor.alert_title'),
    warning: translate('redfish.processor.alert_warning'),
    critical: translate('redfish.processor.alert_critical'),
    restored: translate('redfish.processor.alert_restored'),
  },
} satisfies Record<string, HardwareAlertLabels>

export const bareMetalAlertTitles = Object.fromEntries(
  Object.entries(hardwareAlerts).map(([rule, labels]) => [rule, labels.title]),
)

export function bareMetalAlertLabels(rule: string) {
  if (Object.hasOwn(hardwareAlerts, rule)) return hardwareAlerts[rule as keyof typeof hardwareAlerts]
}

export function bareMetalAlertSource(rule: string, source: string | undefined) {
  if (source === 'warning' || source === 'critical') return bareMetalAlertLabels(rule)?.[source]
}
