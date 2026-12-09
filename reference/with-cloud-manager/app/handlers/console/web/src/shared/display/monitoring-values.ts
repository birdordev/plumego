import { consoleLocale, translate } from '../i18n/runtime'

const number = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 1 })
const timestamp = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'medium' })
const tick = new Intl.DateTimeFormat(consoleLocale, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })

export const amount = (value: number) => number.format(value)
export const milli = (value: number) => translate('pod.milli', amount(value))
export function memory(value: number) {
  return value >= 1024 ** 3 ? translate('pod.gib', amount(value / (1024 ** 3))) : translate('pod.mib', amount(value / (1024 ** 2)))
}
export const dateText = (value: string) => timestamp.format(new Date(value))
export const dateTick = (value: number) => tick.format(new Date(value))
export function throughput(value: number) {
  return value >= 1024 ** 2 ? translate('pod.mib_per_second', amount(value / (1024 ** 2))) : translate('pod.kib_per_second', amount(value / 1024))
}
export const ratio = (value: number) => translate('pod.percent', amount(value * 100))
