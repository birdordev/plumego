import { existsSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import config from '../src/shared/i18n/locales.json' with { type: 'json' }
import { validateLocales } from '../src/shared/i18n/match-locale.mjs'
import { readCatalog } from './locale-catalogs.mjs'

const messageDirectory = new URL('../src/shared/i18n/messages/', import.meta.url)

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

export function readLocaleResource(id, directory) {
  const metadata = new URL('locale.json', directory)
  const settings = existsSync(metadata) ? readCatalog(metadata) : { direction: 'ltr' }
  const { direction } = settings
  if (Object.keys(settings).length !== 1 || (direction !== 'ltr' && direction !== 'rtl')) {
    throw new Error(fileURLToPath(metadata) + ' must contain only a direction of ltr or rtl')
  }
  return {
    id,
    direction,
    startup: new URL('startup.json', directory),
    catalogs: consoleCatalogs(new URL('console/', directory)),
  }
}

export function readLocaleRegistry(directory = messageDirectory, defaultLocale = config.defaultLocale) {
  const locales = readdirSync(directory, { withFileTypes: true })
    .filter((entry) => entry.isDirectory())
    .map((entry) => entry.name)
    .sort()

  validateLocales(defaultLocale, locales)
  const resources = [defaultLocale, ...locales.filter((locale) => locale !== defaultLocale)].map((id) =>
    readLocaleResource(id, new URL(id + '/', directory)))
  return { defaultLocale, resources }
}
