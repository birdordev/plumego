import { randomUUID } from 'node:crypto'
import { existsSync, mkdirSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { validateLocales } from '../src/shared/i18n/match-locale.mjs'
import { loadLocaleCatalogs, readCatalog } from './locale-catalogs.mjs'
import { readLocaleRegistry, readLocaleResource } from './locale-registry.mjs'
import { checkSourceMessages, readSourceMessages } from './locale-verification.mjs'

function prepareLocale(locale, directory, fallback) {
  const { defaultLocale, resources } = readLocaleRegistry(directory, fallback)
  if (resources.some(({ id }) => id === locale)) throw new Error('language already published ' + locale)
  validateLocales(defaultLocale, [defaultLocale, locale])
  const [source] = resources
  return {
    source,
    resources,
    draft: new URL(`../../drafts/${locale}/`, source.startup),
    target: new URL(`../${locale}/`, source.startup),
  }
}

function sourceFiles(source) {
  const { startupMessages, layout } = loadLocaleCatalogs([source])
  return [
    { name: 'startup.json', keys: Object.keys(startupMessages.get(source.id)) },
    ...Array.from(layout, ([name, messages]) => ({ name: 'console/' + name, keys: [...messages.keys()] })),
  ]
}

export function scaffoldLocale(locale, directory, fallback) {
  const { source, draft } = prepareLocale(locale, directory, fallback)
  if (existsSync(draft)) throw new Error('language draft already exists ' + locale)

  const files = sourceFiles(source).map(({ name, keys }) => {
    const entries = Object.fromEntries(keys.map((key) => [key, '']))
    return { name, text: JSON.stringify(entries, null, 2) + '\n' }
  })

  mkdirSync(new URL('../', draft), { recursive: true })
  mkdirSync(draft)
  try {
    mkdirSync(new URL('console/', draft))
    for (const { name, text } of files) writeFileSync(new URL(name, draft), text, { flag: 'wx' })
  } catch (error) {
    rmSync(draft, { recursive: true, force: true })
    throw error
  }
  return draft
}

export function syncLocale(locale, directory, fallback) {
  const { source, draft } = prepareLocale(locale, directory, fallback)
  if (!existsSync(draft)) throw new Error('language draft does not exist ' + locale)

  const updates = sourceFiles(source).map(({ name, keys }) => {
    const url = new URL(name, draft)
    const entries = existsSync(url) ? readCatalog(url) : {}
    const missing = keys.filter((key) => !Object.hasOwn(entries, key))
    const additions = Object.fromEntries(missing.map((key) => [key, '']))
    return { url, entries: { ...entries, ...additions }, count: missing.length }
  }).filter(({ count }) => count > 0)

  mkdirSync(new URL('console/', draft), { recursive: true })
  for (const { url, entries } of updates) {
    const staging = new URL('.locale-' + randomUUID() + '.tmp', url)
    try {
      writeFileSync(staging, JSON.stringify(entries, null, 2) + '\n', { flag: 'wx' })
      renameSync(staging, url)
    } finally {
      rmSync(staging, { force: true })
    }
  }
  return { draft, addedKeys: updates.reduce((total, { count }) => total + count, 0) }
}

export async function publishLocale(locale, directory, fallback, sourceDirectory) {
  const { resources, draft, target } = prepareLocale(locale, directory, fallback)
  if (!existsSync(draft)) throw new Error('language draft does not exist ' + locale)
  const messages = await readSourceMessages(sourceDirectory)
  const { businessMessages } = loadLocaleCatalogs([...resources, readLocaleResource(locale, draft)])
  checkSourceMessages(messages, businessMessages)
  renameSync(draft, target)
  return target
}

if (fileURLToPath(import.meta.url) === resolve(process.argv[1] ?? '')) {
  try {
    const [command, locale, ...extra] = process.argv.slice(2)
    if (!['init', 'sync', 'publish'].includes(command) || !locale || extra.length) {
      throw new Error('usage: npm run locale:<init|sync|publish> -- <BCP 47 language tag>')
    }
    if (command === 'init') {
      const draft = scaffoldLocale(locale)
      console.log(`Generated ${fileURLToPath(draft)}. Fill in the translations, then run npm run locale:publish -- ${locale}`)
    } else if (command === 'sync') {
      const { draft, addedKeys } = syncLocale(locale)
      console.log(`Added ${addedKeys} missing translation keys in ${fileURLToPath(draft)}.`)
    } else {
      const target = await publishLocale(locale)
      console.log(`Published ${fileURLToPath(target)}. Restart Vite if it is running.`)
    }
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
