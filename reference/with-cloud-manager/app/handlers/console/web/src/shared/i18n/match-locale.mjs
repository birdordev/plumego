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
  throw new Error('语言清单须使用唯一、规范且无扩展的 BCP 47 标签，并包含默认语言')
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
      matches.find(({ expanded }) => expanded.script === script)
    if (match) return match.id
    if (!locale.script && matches.length) return matches[0].id
  }
  return fallback
}
