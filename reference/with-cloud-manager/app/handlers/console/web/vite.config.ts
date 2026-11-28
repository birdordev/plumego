import react from '@vitejs/plugin-react'
import { readFileSync } from 'node:fs'
import { defineConfig, loadEnv, type Plugin } from 'vite'
import localeConfig from './src/shared/i18n/locales.json' with { type: 'json' }

function localizedEntry() {
  const { defaultLocale, supportedLocales } = localeConfig
  const resources = new Map(supportedLocales.map((locale) => [locale, JSON.parse(readFileSync(
    new URL(`./src/shared/i18n/messages/${locale}/startup.json`, import.meta.url), 'utf8',
  )) as Record<string, string>]))
  const escape = (text: string) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;')
  return (html: string) => html
    .replace('__CONSOLE_LOCALE__', escape(defaultLocale))
    .replace('__CONSOLE_TITLE__', () => escape(resources.get(defaultLocale)!['console.title']))
    .replace('__CONSOLE_NOSCRIPT__', () => supportedLocales.map((locale) =>
      `<p lang="${escape(locale)}">${escape(resources.get(locale)!['console.javascriptRequired'])}</p>`).join(''))
}

function consoleLocales(): Plugin {
  const module = 'virtual:console-locales'
  const resolved = '\0' + module
  const path = (locale: string, file: string) => JSON.stringify(`/src/shared/i18n/messages/${locale}/${file}.json`)
  const locales = localeConfig.supportedLocales
  const registry = [
    ...locales.map((locale, index) => `import startup${index} from ${path(locale, 'startup')}`),
    'export const bootResources = {' + locales.map((locale, index) => `${JSON.stringify(locale)}:startup${index}`).join(',') + '}',
    'export const catalogLoaders = {' + locales.map((locale) =>
      `${JSON.stringify(locale)}:()=>import(${path(locale, 'console')}).then((module)=>module.default)`).join(',') + '}',
  ].join('\n')
  return {
    name: 'cloud-manager-console-locales',
    resolveId: (id) => id === module ? resolved : undefined,
    load: (id) => id === resolved ? registry : undefined,
    transformIndexHtml: localizedEntry(),
  }
}

export default defineConfig(({ mode }) => {
  const { CLOUD_MANAGER_DEV_API } = loadEnv(mode, process.cwd(), 'CLOUD_MANAGER_')
  const proxy = CLOUD_MANAGER_DEV_API
    ? Object.fromEntries(['/v1', '/console/login', '/console/logout', '/console/session'].map((path) =>
        [path, { target: CLOUD_MANAGER_DEV_API }]))
    : undefined

  return {
    base: '/console/',
    plugins: [consoleLocales(), react()],
    server: { host: 'localhost', proxy },
    build: {
      outDir: '_embedded',
      license: { fileName: 'third-party-licenses.md' },
      cssCodeSplit: false,
      rolldownOptions: {
        output: {
          entryFileNames: 'app.js',
          chunkFileNames: 'assets/[name]-[hash].js',
          assetFileNames: 'styles[extname]',
          codeSplitting: {
            groups: [
              { name: 'react-runtime', test: /[\\/]node_modules[\\/](?:react|react-dom|scheduler)[\\/]/ },
              { name: 'zod', test: /[\\/]node_modules[\\/]zod[\\/]/ },
            ],
          },
        },
      },
    },
  }
})
