import { translate } from '../i18n/runtime'
import { ConsoleIcon } from './ConsoleIcon'

export function ConsoleBrand() {
  return <p className="brand">
    <span className="mark"><ConsoleIcon name="cloud" /></span>
    <span className="brand-wordmark">{translate('console.title')}</span>
  </p>
}
