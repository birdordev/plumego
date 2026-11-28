import { translate } from '../../../shared/i18n/runtime'
import type { ReactNode } from 'react'
import { timestamp } from '../../../shared/display/time'
import type { ClusterAsset, ClusterSnapshotReader } from './snapshot'
import { useClusterSnapshot } from './useClusterSnapshot'

type Props<T> = {
  base: string
  signal: AbortSignal
  cluster: ClusterAsset
  label: string
  unit: string
  read: ClusterSnapshotReader<T>
  children: (items: T[], snapshot: string, usable: boolean) => ReactNode
}

export function ClusterSnapshotPanel<T>({ base, cluster, label, unit, read, signal, children }: Props<T>) {
  const { page, busy, changed, error, reload, more } = useClusterSnapshot(base, cluster, read, label, signal)
  return (
    <section aria-busy={busy}>
      {page ? <p>{cluster.name || cluster.id} · {page.total} {unit}{label}{(' ' + translate('ui.time_for_collection') + ' ')}{timestamp(page.observed_at)}</p> : null}
      {busy ? <p role="status">{translate('ui.reading')}{label}…</p> : null}
      {error ? <p role="alert" className="notice" data-error="true">{error}</p> : null}
      {changed ? <p role="status">{label}{translate('ui.the_snapshot_has_been_updated_please_reload_from_the_first_page')}</p> : null}
      {page?.total === 0 ? <p>{translate('ui.there_s_no_current_snapshot')}{label}。</p> : null}
      {page?.items.length ? children(page.items, page.snapshot, !changed && !error && !busy) : null}
      <div className="table-actions">
        {changed || error ? <button type="button" disabled={busy} onClick={reload}>{translate('ui.reload_snapshot')}</button> : null}
        {!changed && page?.next_offset ? <button type="button" disabled={busy} onClick={more}>{translate('ui.load_more')}{label}</button> : null}
      </div>
    </section>
  )
}
