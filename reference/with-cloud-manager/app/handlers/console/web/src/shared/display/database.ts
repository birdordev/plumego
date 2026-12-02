import { translate } from '../i18n/runtime'

const engineNames = new Map([
  ['mysql', () => translate('database.engine.mysql')],
  ['postgresql', () => translate('database.engine.postgresql')],
  ['sqlserver', () => translate('database.engine.sqlserver')],
  ['mariadb', () => translate('database.engine.mariadb')],
])

export function databaseEngineName(engine: string) {
  return engineNames.get(engine)?.() ?? engine
}
