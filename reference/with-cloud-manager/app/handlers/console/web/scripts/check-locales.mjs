import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import { hasMessageArity } from '../src/shared/i18n/message-template.mjs'
import { readLocaleRegistry, startupMessageKeys } from './locale-registry.mjs'
import { consoleMessages } from './locale-source.mjs'

const startup = new Map(startupMessageKeys.map((key) => [key, 0]))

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
    if (!hasMessageArity(text, arity)) {
      throw new Error(path + ' interpolation does not match the call for ' + key)
    }
  }
  for (const key of Object.keys(entries)) {
    if (!expected.has(key)) throw new Error(path + ' contains an undeclared translation ' + key)
  }
}

async function loadConsoleParts(resource) {
  return new Map(await Promise.all(resource.catalogs.map(async ({ name, url }) => {
    const path = fileURLToPath(url)
    return [name, { path, entries: await readCatalog(path) }]
  })))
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
  const { resources } = readLocaleRegistry()
  const [defaultResource] = resources
  const defaultParts = await loadConsoleParts(defaultResource)
  const layout = consoleLayout(defaultParts, messages)
  for (const resource of resources) {
    const path = fileURLToPath(resource.startup)
    checkCatalog(path, await readCatalog(path), startup)
    const parts = resource === defaultResource ? defaultParts : await loadConsoleParts(resource)
    checkConsoleParts(resource.id, parts, layout)
  }
  console.log(`Verified ${resources.length} locales and ${startup.size + messages.size} console messages`)
}
