import { z } from 'zod'
import { pageSchema } from '../../../shared/api/page'
import { request } from '../../session/client'
import { protectionCounts, protectionEvidence, protectionItem, protectionReportFields, protectionSummary } from '../protection/api'

const summary = protectionSummary.extend({ restore_windows: protectionCounts })
  .refine(({ total, inventory_unavailable, refresh_failed, backups, restore_windows }) => (
    inventory_unavailable <= total && refresh_failed <= total &&
    [backups, restore_windows].every((row) => Object.values(row).reduce((sum, value) => sum + value, 0) === total)
  ))
const report = pageSchema(protectionItem.extend({ restore_windows: protectionEvidence })).extend({ ...protectionReportFields, summary })
export type DatabaseProtectionReport = z.infer<typeof report>

export function readDatabaseProtection(path: string, signal: AbortSignal) {
  return request(path, { signal }, report)
}
