import { readFileSync } from 'node:fs'
import type { Plugin } from 'vite'
import { discoverLocales, messageDirectory } from './scripts/locale-registry.mjs'
import localeConfig from './src/shared/i18n/locales.json' with { type: 'json' }

function localizedEntry(html: string, defaultLocale: string, locales: readonly string[]) {
  const resources = new Map(locales.map((locale) => [locale, JSON.parse(readFileSync(
    new URL(`${locale}/startup.json`, messageDirectory), 'utf8',
  )) as Record<string, string>]))
  const escape = (text: string) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;')
  return html
    .replace('__CONSOLE_LOCALE__', () => escape(defaultLocale))
    .replace('__CONSOLE_TITLE__', () => escape(resources.get(defaultLocale)!['console.title']))
    .replace('__CONSOLE_NOSCRIPT__', () => locales.map((locale) =>
      `<p lang="${escape(locale)}">${escape(resources.get(locale)!['console.javascriptRequired'])}</p>`).join(''))
}

const registryId = 'virtual:console-locales'
const catalogPrefix = registryId + '/'

export function consoleLocales(): Plugin {
  const { defaultLocale } = localeConfig
  const locales = discoverLocales(messageDirectory, defaultLocale)
  const resourcePath = (locale: string, file: string) => JSON.stringify('/src/shared/i18n/messages/' + locale + '/' + file)
  const registry = [
    ...locales.map((locale, index) => 'import startup' + index + ' from ' + resourcePath(locale, 'startup.json')),
    'export const defaultLocale = ' + JSON.stringify(defaultLocale),
    'export const supportedLocales = ' + JSON.stringify(locales),
    'export const bootResources = {' + locales.map((locale, index) => JSON.stringify(locale) + ':startup' + index).join(',') + '}',
    'export const catalogLoaders = {' + locales.map((locale) =>
      JSON.stringify(locale) + ':()=>import(' + JSON.stringify(catalogPrefix + locale) + ').then((module)=>module.default)').join(',') + '}',
  ].join('\n')

  const catalogs = new Map(locales.map((locale) => [catalogPrefix + locale, [
    "const parts = import.meta.glob(" + resourcePath(locale, 'console/*.json') + ", { eager: true, import: 'default' })",
    'export default Object.assign({}, ...Object.values(parts))',
  ].join('\n')]))

  return {
    name: 'cloud-manager-console-locales',
    resolveId(id) {
      if (id === registryId || catalogs.has(id)) return '\0' + id
    },
    load(id) {
      if (id === '\0' + registryId) return registry
      if (id.startsWith('\0' + catalogPrefix)) return catalogs.get(id.slice(1))
    },
    transformIndexHtml(html) {
      return localizedEntry(html, defaultLocale, locales)
    },
  }
}
