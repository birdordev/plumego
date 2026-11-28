import { bootResources, catalogLoaders } from 'virtual:console-locales'
import config from './locales.json'
import { resolveLocale } from './match-locale.mjs'

const storageKey = 'cloud-manager.console.locale'
export const localeQueryKey = 'lang'
export const consoleLocales: readonly string[] = config.supportedLocales

function storedLocale() {
  try {
    return window.localStorage.getItem(storageKey)
  } catch {
    return null
  }
}

const requestedLocale = new URLSearchParams(window.location.search).get(localeQueryKey)
export const consoleLocale = resolveLocale(
  [requestedLocale, storedLocale(), ...navigator.languages],
  consoleLocales,
  config.defaultLocale,
)

let catalog = bootResources[consoleLocale]

export async function loadConsoleLocale() {
  document.documentElement.lang = consoleLocale
  document.title = translate('console.title')
  const localized = await catalogLoaders[consoleLocale]()
  catalog = { ...localized, ...catalog }
}

export function localeLabel(locale: string) {
  return bootResources[locale]['console.languageName']
}

export function chooseConsoleLocale(locale: string) {
  if (!consoleLocales.includes(locale) || locale === consoleLocale) return
  const target = new URL(window.location.href)
  try {
    window.localStorage.setItem(storageKey, locale)
    target.searchParams.delete(localeQueryKey)
  } catch {
    target.searchParams.set(localeQueryKey, locale)
  }
  if (target.href === window.location.href) {
    window.location.reload()
  } else {
    window.location.replace(target)
  }
}

export function translate(key: string, ...values: unknown[]): string {
  const value = Object.hasOwn(catalog, key) ? catalog[key] : key
  return value.replace(/\{\{(\d+)}}/g, (match, index: string) =>
    Number(index) < values.length ? String(values[Number(index)]) : match)
}
