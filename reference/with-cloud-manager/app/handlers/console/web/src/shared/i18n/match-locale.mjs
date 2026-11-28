function parseLocale(value) {
  try {
    return new Intl.Locale(value)
  } catch {
    return undefined
  }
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
    const match = matches.find(({ expanded }) => expanded.script === script && expanded.region === region) ??
      matches.find(({ expanded }) => expanded.script === script) ?? matches[0]
    if (match) return match.id
  }
  return fallback
}
