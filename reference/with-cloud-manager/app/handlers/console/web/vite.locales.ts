import { relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { normalizePath, type Plugin } from 'vite'
import { loadLocaleCatalogs } from './scripts/locale-catalogs.mjs'
import { readLocaleRegistry, type LocaleResource } from './scripts/locale-registry.mjs'

function localizedEntry(html: string, resources: readonly LocaleResource[], startup: ReturnType<typeof loadLocaleCatalogs>['startupMessages']) {
  const [defaultResource] = resources
  const escape = (text: string) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;')
  return html
    .replace('__CONSOLE_LOCALE__', () => escape(defaultResource.id))
    .replace('__CONSOLE_DIRECTION__', () => defaultResource.direction)
    .replace('__CONSOLE_TITLE__', () => escape(startup.get(defaultResource.id)!['console.title']))
    .replace('__CONSOLE_NOSCRIPT__', () => resources.map(({ id, direction }) =>
      `<p lang="${escape(id)}" dir="${direction}">${escape(startup.get(id)!['console.javascriptRequired'])}</p>`).join(''))
}

const webDirectory = fileURLToPath(new URL('.', import.meta.url))
const registryId = 'virtual:console-locales'
const catalogPrefix = registryId + '/'

export function consoleLocales(): Plugin {
  const { defaultLocale, resources } = readLocaleRegistry()
  const { startupMessages } = loadLocaleCatalogs(resources)
  const resourcePath = (url: URL) => JSON.stringify('/' + normalizePath(relative(webDirectory, fileURLToPath(url))))
  const registry = [
    ...resources.map(({ startup }, index) => 'import startup' + index + ' from ' + resourcePath(startup)),
    'export const defaultLocale = ' + JSON.stringify(defaultLocale),
    'export const locales = [',
    ...resources.map(({ id, direction }, index) =>
      `{ id: ${JSON.stringify(id)}, direction: ${JSON.stringify(direction)}, startup: startup${index}, load: () => import(${JSON.stringify(catalogPrefix + id)}).then((module) => module.default) },`),
    ']',
  ].join('\n')

  const catalogs = new Map(resources.map(({ id, catalogs }) => {
    const parts = catalogs.map(({ url }, index) => ({ name: 'part' + index, path: resourcePath(url) }))
    const source = [
      ...parts.map(({ name, path }) => `import ${name} from ${path}`),
      `export default { ${parts.map(({ name }) => '...' + name).join(', ')} }`,
    ].join('\n')
    return [catalogPrefix + id, source]
  }))

  return {
    name: 'cloud-manager-console-locales',
    resolveId(id) {
      if (id === registryId || catalogs.has(id)) return '\0' + id
    },
    load(id) {
      if (id === '\0' + registryId) return registry
      if (id.startsWith('\0' + catalogPrefix)) return catalogs.get(id.slice(1))
    },
    transformIndexHtml(html, { server }) {
      const startup = server ? loadLocaleCatalogs(resources).startupMessages : startupMessages
      return localizedEntry(html, resources, startup)
    },
  }
}
