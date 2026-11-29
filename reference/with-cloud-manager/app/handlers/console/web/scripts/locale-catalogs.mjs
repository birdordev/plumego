import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import { messageArity } from '../src/shared/i18n/message-template.mjs'

export const startupMessageKeys = Object.freeze([
  'console.title',
  'console.loadError',
  'console.language',
  'console.languageName',
  'console.javascriptRequired',
])

const startupContract = new Map(startupMessageKeys.map((key) => [key, 0]))

export function readCatalog(url) {
  const path = fileURLToPath(url)
  const source = readFileSync(url, 'utf8')
  let entries
  try {
    entries = JSON.parse(source)
  } catch (error) {
    throw new Error(path + ' contains invalid JSON: ' + error.message, { cause: error })
  }
  const [statement] = ts.parseJsonText(path, source).statements
  if (!statement || !ts.isObjectLiteralExpression(statement.expression)) {
    throw new Error(path + ' must contain a JSON object')
  }
  if (statement.expression.properties.length !== Object.keys(entries).length) {
    throw new Error(path + ' contains duplicate translation keys')
  }
  return entries
}

function catalogContract(url, entries) {
  const path = fileURLToPath(url)
  return new Map(Object.entries(entries).map(([key, text]) => {
    if (typeof text !== 'string' || !text.trim()) throw new Error(path + ' is missing translation ' + key)
    const arity = messageArity(text)
    if (arity === undefined) throw new Error(path + ' contains invalid placeholders for ' + key)
    return [key, arity]
  }))
}

function checkContract(path, actual, expected, description) {
  for (const [key, arity] of expected) {
    if (!actual.has(key)) throw new Error(path + ' is missing ' + description + ' ' + key)
    if (actual.get(key) !== arity) throw new Error(path + ' interpolation count mismatch for ' + key)
  }
  for (const key of actual.keys()) {
    if (!expected.has(key)) throw new Error(path + ' contains an undeclared ' + description + ' ' + key)
  }
}

function readStartupCatalog(url) {
  const entries = readCatalog(url)
  checkContract(fileURLToPath(url), catalogContract(url, entries), startupContract, 'startup translation')
  return entries
}

export function loadLocaleCatalogs(resources) {
  const [defaultResource, ...otherResources] = resources
  const startupMessages = new Map([[defaultResource.id, readStartupCatalog(defaultResource.startup)]])
  const businessMessages = new Map()
  const layout = new Map()
  for (const { name, url } of defaultResource.catalogs) {
    const path = fileURLToPath(url)
    const contract = catalogContract(url, readCatalog(url))
    if (!contract.size) throw new Error(path + ' has no entries')
    for (const [key, arity] of contract) {
      if (startupContract.has(key) || businessMessages.has(key)) {
        throw new Error(path + ' translation already defined in another catalog ' + key)
      }
      businessMessages.set(key, arity)
    }
    layout.set(name, contract)
  }
  for (const resource of otherResources) {
    startupMessages.set(resource.id, readStartupCatalog(resource.startup))
    const files = new Map(resource.catalogs.map(({ name, url }) => [name, url]))
    for (const [name, contract] of layout) {
      const url = files.get(name)
      if (!url) throw new Error(resource.id + ' is missing business catalog ' + name)
      checkContract(fileURLToPath(url), catalogContract(url, readCatalog(url)), contract, 'translation')
      files.delete(name)
    }
    for (const name of files.keys()) {
      throw new Error(resource.id + ' contains an undeclared business catalog ' + name)
    }
  }
  return { startupMessages, businessMessages, layout }
}
