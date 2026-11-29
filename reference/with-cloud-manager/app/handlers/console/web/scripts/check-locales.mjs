import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { loadLocaleCatalogs, startupMessageKeys } from './locale-catalogs.mjs'
import { readLocaleRegistry } from './locale-registry.mjs'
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

const messages = await collect()
if (process.argv[2] === '--list') {
  console.log(JSON.stringify(Object.fromEntries([...messages].sort()), null, 2))
} else {
  const { resources } = readLocaleRegistry()
  const { businessMessages: catalog } = loadLocaleCatalogs(resources)
  for (const [key, arity] of messages) {
    if (!catalog.has(key)) throw new Error('default language is missing translation ' + key)
    if (catalog.get(key) !== arity) throw new Error('default language interpolation does not match the call for ' + key)
  }
  for (const key of catalog.keys()) {
    if (!messages.has(key)) throw new Error('default language contains an unused translation ' + key)
  }
  console.log(`Verified ${resources.length} locales and ${startup.size + messages.size} console messages`)
}
