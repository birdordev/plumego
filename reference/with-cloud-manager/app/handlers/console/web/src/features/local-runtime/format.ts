import { consoleLocale, translate } from '@/shared/i18n/runtime'

const dateFormat = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'short' })

export function dateText(value?: string) {
  return value ? dateFormat.format(new Date(value)) : translate('ui.unknown')
}
