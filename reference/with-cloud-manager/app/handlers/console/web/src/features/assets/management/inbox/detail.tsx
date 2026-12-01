import { useState } from 'react'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { openDetail } from '../../../../shared/detail/store'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import { TakeoverSummary } from '../TakeoverActivity'
import { TakeoverReviewForm } from '../TakeoverReviewForm'
import type { Takeover } from '../takeover-api'
import { managementTakeoverCollection, type PendingTakeover } from './collection'

export function showTakeover(base: string, item: PendingTakeover, canReview: boolean) {
  const query = new URLSearchParams({ account: item.account, region: item.region })
  const path = base + '/assets/' + encodeURIComponent(item.kind) + '/' + encodeURIComponent(item.asset_id) + '/management/takeover?' + query
  openDetail(translate('ui.management_takeover'), (stamp, signal) => <TakeoverDetail key={stamp} {...{ base, item, path, stamp, signal, canReview }} />)
}

function TakeoverDetail({ base, item, path, stamp, signal, canReview }: {
  base: string; item: PendingTakeover; path: string; stamp: number; signal: AbortSignal; canReview: boolean
}) {
  const [reviewed, setReviewed] = useState<Takeover>()
  return <>
    <DetailFields fields={[
      [translate('ui.resources'), item.name || item.asset_id], [translate('ui.resource_id'), item.asset_id],
      [translate('ui.resource_type'), item.kind],
      [translate('ui.cloud_account'), item.account], [translate('ui.region'), item.region],
      [translate('ui.applicant'), item.requester], [translate('ui.expires_at'), timestamp(item.expires_at)],
    ]} />
    <TakeoverSummary takeover={reviewed ?? item} />
    {canReview && !reviewed && <TakeoverReviewForm path={path} stamp={stamp} signal={signal} id={item.id} onSaved={(result) => {
      setReviewed(result)
      if (managementTakeoverCollection.snapshot().scope?.base === base) void managementTakeoverCollection.refresh()
    }} />}
  </>
}
