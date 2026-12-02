import { pageSchema } from '../../../shared/api/page'
import { request } from '../../session/client'
import { protectionItem, protectionReportFields, protectionSummary } from '../protection/api'

const summary = protectionSummary.refine(({ total, inventory_unavailable, refresh_failed, backups }) => (
  inventory_unavailable <= total && refresh_failed <= total &&
  Object.values(backups).reduce((sum, value) => sum + value, 0) === total
))
const report = pageSchema(protectionItem).extend({ ...protectionReportFields, summary })

export function readCacheProtection(path: string, signal: AbortSignal) {
  return request(path, { signal }, report)
}
