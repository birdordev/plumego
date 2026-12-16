import { translate } from '@/shared/i18n/runtime'
import { readRecoveryOperations, recoveryPageSize, type RecoveryEntry } from './api'
import { recoveryBreach, recoveryEntryOutcome } from './labels'

const recordLimit = 2_000
const pageLimit = Math.ceil(recordLimit / recoveryPageSize)

export async function collectRecoveryReport(base: string, scope: { tenant: string; project: string },
  filters: string, signal: AbortSignal,
) {
  const applied = new URLSearchParams(filters)
  applied.delete('after')
  const query = new URLSearchParams(applied)
  const items: Array<RecoveryEntry & { outcome: ReturnType<typeof recoveryEntryOutcome>; breach?: ReturnType<typeof recoveryBreach> }> = []
  const cursorHistory = new Set<string>()
  const recordKeys = new Set<string>()
  const startedAt = new Date().toISOString()

  for (let page = 0; page < pageLimit; page++) {
    signal.throwIfAborted()
    const result = await readRecoveryOperations(base + '/recovery-operations' + (query.size ? '?' + query : ''), signal)
    signal.throwIfAborted()
    for (const item of result.items) {
      const key = JSON.stringify([item.connector, item.id])
      if (recordKeys.has(key)) throw new Error(translate('recovery_ledger.export_invalid_page'))
      recordKeys.add(key)
      items.push({ ...item, outcome: recoveryEntryOutcome(item), breach: recoveryBreach(item) })
    }
    if (!result.next) {
      return { version: 1, ...scope, filters: Object.fromEntries(applied), started_at: startedAt,
        finished_at: new Date().toISOString(), items }
    }
    if (result.items.length === 0 || cursorHistory.has(result.next)) {
      throw new Error(translate('recovery_ledger.export_invalid_page'))
    }
    cursorHistory.add(result.next)
    query.set('after', result.next)
  }
  throw new Error(translate('recovery_ledger.export_limit', recordLimit))
}
