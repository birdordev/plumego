import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { validateLocales } from '../src/shared/i18n/match-locale.mjs'
import { loadLocaleCatalogs } from './locale-catalogs.mjs'
import { readLocaleRegistry } from './locale-registry.mjs'

export function scaffoldLocale(locale, directory, fallback) {
  const { defaultLocale, resources } = readLocaleRegistry(directory, fallback)
  if (resources.some(({ id }) => id === locale)) throw new Error('language already exists ' + locale)
  validateLocales(defaultLocale, [defaultLocale, locale])

  const [source] = resources
  const target = new URL(`../${locale}/`, source.startup)
  const { startupMessages, layout } = loadLocaleCatalogs([source])
  const files = [
    { name: 'startup.json', keys: Object.keys(startupMessages.get(defaultLocale)) },
    ...Array.from(layout, ([name, messages]) => ({ name: 'console/' + name, keys: [...messages.keys()] })),
  ].map(({ name, keys }) => {
    const entries = Object.fromEntries(keys.map((key) => [key, '']))
    return { name, text: JSON.stringify(entries, null, 2) + '\n' }
  })

  mkdirSync(target)
  try {
    mkdirSync(new URL('console/', target))
    for (const { name, text } of files) writeFileSync(new URL(name, target), text, { flag: 'wx' })
  } catch (error) {
    rmSync(target, { recursive: true, force: true })
    throw error
  }
  return target
}

if (fileURLToPath(import.meta.url) === resolve(process.argv[1] ?? '')) {
  try {
    const args = process.argv.slice(2)
    if (args.length !== 1) throw new Error('usage: npm run locale:init -- <BCP 47 language tag>')
    const target = scaffoldLocale(args[0])
    console.log(`Generated ${fileURLToPath(target)}; fill in all translations, then run npm run check:locales`)
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
