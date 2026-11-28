import { consoleLocale } from '../i18n/runtime'

const list = new Intl.ListFormat(consoleLocale)

export function formatList(items: readonly string[]) {
  return list.format(items)
}
