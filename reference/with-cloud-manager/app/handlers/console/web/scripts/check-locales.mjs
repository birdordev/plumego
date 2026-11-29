import { loadLocaleCatalogs, startupMessageKeys } from './locale-catalogs.mjs'
import { readLocaleRegistry } from './locale-registry.mjs'
import { checkSourceMessages, readSourceMessages } from './locale-verification.mjs'

const messages = await readSourceMessages()
if (process.argv[2] === '--list') {
  console.log(JSON.stringify(Object.fromEntries([...messages].sort()), null, 2))
} else {
  const { resources } = readLocaleRegistry()
  const { businessMessages: catalog } = loadLocaleCatalogs(resources)
  checkSourceMessages(messages, catalog)
  console.log(`Verified ${resources.length} locales and ${startupMessageKeys.length + messages.size} console messages`)
}
