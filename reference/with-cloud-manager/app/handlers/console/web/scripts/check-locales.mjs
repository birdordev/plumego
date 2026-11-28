import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import config from '../src/shared/i18n/locales.json' with { type: 'json' }
import { discoverLocales, messageDirectory } from './locale-registry.mjs'
import { consoleMessages } from './locale-source.mjs'

const resourceRoot = fileURLToPath(messageDirectory)
const startup = new Map(['console.title', 'console.loadError', 'console.language', 'console.languageName',
  'console.javascriptRequired'].map((key) => [key, 0]))

async function collect() {
  const files = await readdir('src', { withFileTypes: true, recursive: true })
  const modules = files.filter((file) => file.isFile() && /\.tsx?$/.test(file.name) && !file.name.endsWith('.d.ts'))
  const messages = new Map()
  const analyses = await Promise.all(modules.map(async (file) => {
    const path = join(file.parentPath, file.name)
    return consoleMessages(await readFile(path, 'utf8'), path)
  }))
  const errors = analyses.flatMap((analysis) => analysis.errors)
  if (errors.length) throw new Error(errors.join('\n'))
  for (const analysis of analyses) {
    for (const [key, arity] of analysis.messages) {
      if (startup.has(key)) {
        if (arity !== startup.get(key)) throw new Error(key + ' startup message interpolation count mismatch')
        continue
      }
      if (messages.has(key) && messages.get(key) !== arity) throw new Error(`interpolation count mismatch for ${key}`)
      messages.set(key, arity)
    }
  }
  return messages
}

async function readCatalog(path) {
  const source = await readFile(path, 'utf8')
  const entries = JSON.parse(source)
  const [statement] = ts.parseJsonText(path, source).statements
  if (!statement || !ts.isObjectLiteralExpression(statement.expression)) {
    throw new Error(path + ' must contain a JSON object')
  }
  if (statement.expression.properties.length !== Object.keys(entries).length) {
    throw new Error(path + ' contains duplicate translation keys')
  }
  return entries
}

function checkCatalog(path, entries, expected) {
  for (const [key, arity] of expected) {
    const text = entries[key]
    if (typeof text !== 'string' || !text.trim()) throw new Error(path + ' is missing translation ' + key)
    const placeholders = new Set([...text.matchAll(/\{\{(\d+)}}/g)].map((match) => Number(match[1])))
    if (placeholders.size !== arity || [...placeholders].some((position) => position >= arity)) {
      throw new Error(path + ' interpolation does not match the call for ' + key)
    }
  }
  for (const key of Object.keys(entries)) {
    if (!expected.has(key)) throw new Error(path + ' contains an undeclared translation ' + key)
  }
}

async function loadConsoleParts(locale) {
  const directory = join(resourceRoot, locale, 'console')
  const parts = new Map()
  for (const name of (await readdir(directory)).sort()) {
    if (!name.endsWith('.json')) continue
    const path = join(directory, name)
    if (!/^[a-z][a-z0-9-]*\.json$/.test(name)) throw new Error(path + ' has an invalid business catalog filename')
    parts.set(name, { path, entries: await readCatalog(path) })
  }
  return parts
}

function consoleLayout(parts, messages) {
  const layout = new Map()
  const assigned = new Set()
  for (const [name, { path, entries }] of parts) {
    const expected = new Map()
    for (const key of Object.keys(entries)) {
      if (!messages.has(key)) throw new Error(path + ' contains an unused translation ' + key)
      if (assigned.has(key)) throw new Error(path + ' translation already defined in another business file ' + key)
      assigned.add(key)
      expected.set(key, messages.get(key))
    }
    if (!expected.size) throw new Error(path + ' has no entries')
    layout.set(name, expected)
  }
  for (const key of messages.keys()) {
    if (!assigned.has(key)) throw new Error('default language is missing translation ' + key)
  }
  return layout
}

function checkConsoleParts(locale, parts, layout) {
  for (const [name, expected] of layout) {
    const part = parts.get(name)
    if (!part) throw new Error(locale + ' is missing business catalog ' + name)
    checkCatalog(part.path, part.entries, expected)
  }
  for (const name of parts.keys()) {
    if (!layout.has(name)) throw new Error(locale + ' contains an undeclared business catalog ' + name)
  }
}

const messages = await collect()
if (process.argv[2] === '--list') {
  console.log(JSON.stringify(Object.fromEntries([...messages].sort()), null, 2))
} else {
  const locales = discoverLocales(messageDirectory, config.defaultLocale)
  const defaultParts = await loadConsoleParts(config.defaultLocale)
  const layout = consoleLayout(defaultParts, messages)
  for (const locale of locales) {
    const path = join(resourceRoot, locale, 'startup.json')
    checkCatalog(path, await readCatalog(path), startup)
    const parts = locale === config.defaultLocale ? defaultParts : await loadConsoleParts(locale)
    checkConsoleParts(locale, parts, layout)
  }
  console.log(`Verified ${locales.length} locales and ${startup.size + messages.size} console messages`)
}
