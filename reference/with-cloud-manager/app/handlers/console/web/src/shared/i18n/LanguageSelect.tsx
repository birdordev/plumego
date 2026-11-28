import { chooseConsoleLocale, consoleLocale, consoleLocales, localeLabel, translate } from './runtime'

export function LanguageSelect() {
  return <select className="language-select" aria-label={translate('console.language')}
    value={consoleLocale} onChange={(event) => chooseConsoleLocale(event.target.value)}>
    {consoleLocales.map((locale) => <option value={locale} key={locale} lang={locale}>{localeLabel(locale)}</option>)}
  </select>
}
