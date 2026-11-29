import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { startupMessageKeys } from './locale-catalogs.mjs'
import { consoleMessages } from './locale-source.mjs'

const startup = new Set(startupMessageKeys)
const consoleSource = new URL('../src/', import.meta.url)

export async function readSourceMessages(directory = consoleSource) {
  const files = await readdir(directory, { withFileTypes: true, recursive: true })
  const modules = files.filter((file) => file.isFile() && /\.tsx?$/.test(file.name) && !file.name.endsWith('.d.ts'))
  const analyses = await Promise.all(modules.map(async (file) => {
    const path = join(file.parentPath, file.name)
    return consoleMessages(await readFile(path, 'utf8'), path)
  }))
  const errors = analyses.flatMap((analysis) => analysis.errors)
  if (errors.length) throw new Error(errors.join('\n'))

  const messages = new Map()
  for (const analysis of analyses) {
    for (const [key, arity] of analysis.messages) {
      if (startup.has(key)) {
        if (arity !== 0) throw new Error(key + ' startup message interpolation count mismatch')
        continue
      }
      if (messages.has(key) && messages.get(key) !== arity) throw new Error(`interpolation count mismatch for ${key}`)
      messages.set(key, arity)
    }
  }
  return messages
}

export function checkSourceMessages(messages, catalog) {
  for (const [key, arity] of messages) {
    if (!catalog.has(key)) throw new Error('default language is missing translation ' + key)
    if (catalog.get(key) !== arity) throw new Error('default language interpolation does not match the call for ' + key)
  }
  for (const key of catalog.keys()) {
    if (!messages.has(key)) throw new Error('default language contains an unused translation ' + key)
  }
}
