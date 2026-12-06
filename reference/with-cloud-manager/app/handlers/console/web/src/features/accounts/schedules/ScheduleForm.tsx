import { translate } from '@/shared/i18n/runtime'
import { useState } from 'react'
import { useDetailAction } from '@/shared/detail/useDetailAction'
import { addSchedule, changeSchedule, type Schedule } from './api'
import { hasGlobalScheduleScope, scheduleIntervalBounds, scheduleIntervalLabel, scheduleKindLabel, scheduleKindsForProvider, scheduleRegionLabel, scheduleTargetLabel } from './kinds'

const findingAlertLabels: Readonly<Partial<Record<string, string>>> = {
  'object-bucket-replication': translate('ui.bucket_protection_replication_not_active'),
  'object-bucket-lifecycle': translate('ui.bucket_protection_lifecycle_expiration_configured'),
  'object-bucket-retention': translate('ui.bucket_protection_retention_flagged'),
}

export function ScheduleForm({ target, current, provider, readable, stamp, signal, saved, cancel }: {
  target: string; current?: Schedule; provider: string; readable: boolean; stamp: number; signal: AbortSignal; saved: () => void; cancel: () => void
}) {
  const [kind, setKind] = useState(current?.kind ?? 'instance')
  const [region, setRegion] = useState(current?.region ?? '')
  const [targetID, setTargetID] = useState('')
  const [intervalInput, setIntervalInput] = useState<string>()
  const [enabled, setEnabled] = useState(current?.enabled ?? readable)
  const [alertOnFinding, setAlertOnFinding] = useState(current?.alert_on_finding ?? false)
  const { busy, run } = useDetailAction(stamp)
  const global = hasGlobalScheduleScope(kind)
  const regional = !global && kind !== 'region'
  const targetLabel = scheduleTargetLabel(kind)
  const bounds = scheduleIntervalBounds(kind)
  const interval = intervalInput ?? String(current?.interval_seconds ?? bounds.initial)
  const findingLabel = findingAlertLabels[kind]
  const valid = Number.isSafeInteger(Number(interval)) && Number(interval) >= bounds.min && Number(interval) <= bounds.max &&
    (!enabled || readable) && (current || !regional || (/^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/.test(region) && region !== 'global')) &&
    (current || !targetLabel || /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/.test(targetID))

  return <form className="catalog-form" onSubmit={(event) => {
    event.preventDefault()
    if (!valid) return
    const settings = { interval_seconds: Number(interval), enabled, alert_on_finding: findingLabel ? alertOnFinding : undefined }
    void run(() => current ? changeSchedule(target, current, settings, signal)
      : addSchedule(target, { ...settings, kind, region: regional ? region : global ? 'global' : '',
        target_id: targetLabel ? targetID : undefined }, signal), saved)
  }}>
    {current ? <p>{current.target_id
      ? translate('ui.schedule_target_reference_with_revision', scheduleKindLabel(current.kind), scheduleRegionLabel(current.region), current.target_id, current.revision)
      : translate('ui.schedule_reference_with_revision', scheduleKindLabel(current.kind), scheduleRegionLabel(current.region), current.revision)}</p> : <>
      <label>{translate('ui.resource_type')}<select value={kind} onChange={(event) => {
        setKind(event.target.value)
        setTargetID('')
        setIntervalInput(undefined)
        setAlertOnFinding(false)
      }}>
        {scheduleKindsForProvider(provider).map((value) => <option value={value} key={value}>{scheduleKindLabel(value)}</option>)}
      </select></label>
      {regional && <label>{translate('ui.region')}<input maxLength={64} required value={region} onChange={(event) => setRegion(event.target.value)} /></label>}
      {targetLabel && <label>{targetLabel}<input maxLength={128} required value={targetID} onChange={(event) => setTargetID(event.target.value)} /></label>}
    </>}
    <label>{scheduleIntervalLabel(kind)}<input type="number" min={bounds.min} max={bounds.max} required value={interval} onChange={(event) => setIntervalInput(event.target.value)} /></label>
    <label><input type="checkbox" checked={enabled} onChange={(event) => setEnabled(event.target.checked)} />{translate('ui.enable_schedule')}</label>
    {findingLabel && <label><input type="checkbox" checked={alertOnFinding} onChange={(event) => setAlertOnFinding(event.target.checked)} />
      {translate('ui.bucket_alert_on_finding', findingLabel)}</label>}
    {!readable && <p>{translate('ui.the_plan_cannot_be_activated_until_the_cloud_account_identificati')}</p>}
    <div className="row-actions">
      <button className="primary" disabled={!valid || busy}>{translate('ui.save_inventory_schedule')}</button>
      <button type="button" disabled={busy} onClick={cancel}>{translate('ui.other_organiser_50faade7')}</button>
    </div>
  </form>
}
