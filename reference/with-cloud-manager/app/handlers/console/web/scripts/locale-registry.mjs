import { readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import config from '../src/shared/i18n/locales.json' with { type: 'json' }
import { validateLocales } from '../src/shared/i18n/match-locale.mjs'

const messageDirectory = new URL('../src/shared/i18n/messages/', import.meta.url)

export const startupMessageKeys = Object.freeze([
  'console.title',
  'console.loadError',
  'console.language',
  'console.languageName',
  'console.javascriptRequired',
])

function consoleCatalogs(directory) {
  return readdirSync(directory, { withFileTypes: true })
    .filter(({ name }) => name.toLowerCase().endsWith('.json'))
    .map((entry) => {
      const { name } = entry
      if (!entry.isFile() || !/^[a-z][a-z0-9-]*\.json$/.test(name)) {
        throw new Error(fileURLToPath(directory) + name + ' is not a valid business catalog file')
      }
      return name
    })
    .sort()
    .map((name) => ({ name, url: new URL(name, directory) }))
}

export function readLocaleRegistry(directory = messageDirectory, defaultLocale = config.defaultLocale) {
  const locales = readdirSync(directory, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name)
    .sort()

  validateLocales(defaultLocale, locales)
  const resources = [defaultLocale, ...locales.filter((locale) => locale !== defaultLocale)].map((id) => ({
    id,
    startup: new URL(`${id}/startup.json`, directory),
    catalogs: consoleCatalogs(new URL(`${id}/console/`, directory)),
  }))
  return { defaultLocale, resources }
}
