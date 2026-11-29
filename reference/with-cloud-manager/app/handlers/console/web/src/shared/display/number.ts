import { consoleLocale } from '../i18n/runtime'

export const formatNumber = new Intl.NumberFormat(consoleLocale).format
export const formatPercent = new Intl.NumberFormat(consoleLocale, { style: 'percent', maximumFractionDigits: 1 }).format
export const formatPrecisePercent = new Intl.NumberFormat(consoleLocale, { style: 'percent', maximumFractionDigits: 2 }).format
export const formatDecimal = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 2 }).format
export const formatSeconds = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'second', unitDisplay: 'short' }).format
