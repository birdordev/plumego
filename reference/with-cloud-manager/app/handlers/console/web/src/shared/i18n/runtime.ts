import { defaultLocale, locales } from 'virtual:console-locales'
import { resolveLocale } from './match-locale.mjs'
import { renderMessage } from './message-template.mjs'

const storageKey = 'cloud-manager.console.locale'
const localeQueryKey = 'lang'
export const consoleLanguages = locales.map(({ id, direction, startup }) => ({ id, direction, label: startup['console.languageName'] }))

function storedLocale() {
  try {
    return window.localStorage.getItem(storageKey)
  } catch {
    return null
  }
}

const requestedLocale = new URLSearchParams(window.location.search).get(localeQueryKey)
const localeIDs = locales.map(({ id }) => id)
export const consoleLocale = resolveLocale([requestedLocale, storedLocale(), ...navigator.languages, navigator.language],
  localeIDs, defaultLocale)

const selected = locales.find(({ id }) => id === consoleLocale)!
let catalog = selected.startup

export function carryConsoleLocale(source: URLSearchParams, target: URLSearchParams) {
  if (source.has(localeQueryKey)) target.set(localeQueryKey, consoleLocale)
}

export async function loadConsoleLocale() {
  document.documentElement.lang = consoleLocale
  document.documentElement.dir = selected.direction
  document.title = translate('console.title')
  const localized = await selected.load()
  catalog = { ...localized, ...selected.startup }
}

export function chooseConsoleLocale(locale: string) {
  if (!localeIDs.includes(locale) || locale === consoleLocale) return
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
  return renderMessage(value, values)
}
