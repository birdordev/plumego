import type { z } from 'zod'
import { translate } from '../../../shared/i18n/runtime'
import type { databaseSchema } from './schema'

const engineNames = new Map([
  ['mysql', translate('database.engine.mysql')],
  ['postgresql', translate('database.engine.postgresql')],
  ['sqlserver', translate('database.engine.sqlserver')],
  ['mariadb', translate('database.engine.mariadb')],
])

export function DatabaseSummary({ database }: { database: z.infer<typeof databaseSchema> }) {
  const engine = engineNames.get(database.engine) ?? database.engine
  return <span className="minor">{[engine, database.version].filter(Boolean).join(' ')}</span>
}
