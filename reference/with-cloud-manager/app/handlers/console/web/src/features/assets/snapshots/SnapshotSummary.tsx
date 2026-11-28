import { translate } from '../../../shared/i18n/runtime'
import type { SnapshotSummaryData } from './schema'

type Props = { parentID?: string; snapshot?: SnapshotSummaryData }

export function SnapshotSummary({ parentID, snapshot }: Props) {
  const summary = [
    parentID && (translate('ui.source_volume') + ' ') + parentID,
    snapshot?.class,
    snapshot?.size_gib && snapshot.size_gib + ' GiB',
  ].filter(Boolean).join(' · ')

  return summary ? <span className="minor">{summary}</span> : null
}
