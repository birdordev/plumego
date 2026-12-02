import type { z } from 'zod'
import { databaseEngineName } from '../../../shared/display/database'
import type { databaseSchema } from './schema'

export function DatabaseSummary({ database }: { database: z.infer<typeof databaseSchema> }) {
  const engine = databaseEngineName(database.engine)
  return <span className="minor">{[engine, database.version].filter(Boolean).join(' ')}</span>
}
