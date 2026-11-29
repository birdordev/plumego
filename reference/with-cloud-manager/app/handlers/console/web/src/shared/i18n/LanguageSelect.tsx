import { chooseConsoleLocale, consoleLanguages, consoleLocale, translate } from './runtime'

export function LanguageSelect() {
  return <select className="language-select" aria-label={translate('console.language')}
    value={consoleLocale} onChange={(event) => chooseConsoleLocale(event.target.value)}>
    {consoleLanguages.map(({ id, direction, label }) => <option value={id} key={id} lang={id} dir={direction}>{label}</option>)}
  </select>
}
