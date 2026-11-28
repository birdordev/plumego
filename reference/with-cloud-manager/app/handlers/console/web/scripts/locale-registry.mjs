import { readdirSync } from 'node:fs'
import { validateLocales } from '../src/shared/i18n/match-locale.mjs'

export const messageDirectory = new URL('../src/shared/i18n/messages/', import.meta.url)

export function discoverLocales(directory, defaultLocale) {
  const locales = readdirSync(directory, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name)
    .sort()

  validateLocales(defaultLocale, locales)
  return [defaultLocale, ...locales.filter((locale) => locale !== defaultLocale)]
}
