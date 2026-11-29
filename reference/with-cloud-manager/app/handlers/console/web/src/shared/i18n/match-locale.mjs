function parseLocale(value) {
  try {
    return new Intl.Locale(value)
  } catch {
    return undefined
  }
}

export function validateLocales(defaultLocale, supported) {
  if (Array.isArray(supported) && supported.includes(defaultLocale) && supported.every((id) =>
    typeof id === 'string' && parseLocale(id)?.baseName === id) && new Set(supported).size === supported.length) {
    return supported
  }
  throw new Error('supported locales must use unique, canonical, extension-free BCP 47 tags and include the default locale')
}

export function resolveLocale(requested, supported, fallback) {
  const locales = supported.map((id) => {
    const locale = new Intl.Locale(id)
    return { id, canonical: locale.baseName, expanded: locale.maximize() }
  })
  for (const tag of requested) {
    if (!tag) continue
    const locale = parseLocale(tag)
    if (!locale) continue
    const exact = locales.find(({ canonical }) => canonical === locale.baseName)
    if (exact) return exact.id
    const { language, script, region } = locale.maximize()
    const matches = locales.filter(({ expanded }) => expanded.language === language)
    const scriptMatches = matches.filter(({ expanded }) => expanded.script === script)
    const match = scriptMatches.find(({ expanded }) => expanded.region === region) ??
      scriptMatches.find(({ canonical }) => locale.script && canonical === `${language}-${locale.script}`) ??
      scriptMatches.find(({ canonical }) => canonical === language) ?? scriptMatches[0]
    if (match) return match.id
    if (!locale.script && matches.length) return matches[0].id
  }
  return fallback
}
