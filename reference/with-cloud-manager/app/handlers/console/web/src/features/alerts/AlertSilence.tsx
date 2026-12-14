import { useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { timestamp } from '@/shared/display/time'

type Props = {
  until?: string
  resolved: boolean
  busy: boolean
  update: (seconds: number) => void
}

export function AlertSilence({ until, resolved, busy, update }: Props) {
  const [duration, setDuration] = useState(3600)
  const active = until && Date.parse(until) > Date.now()
  if (resolved && !active) return null
  return <fieldset disabled={busy}>
    <legend>{translate('alert_silence.title')}</legend>
    {active ? <p>{translate('alert_silence.until', timestamp(until))}</p> : null}
    <div className="row-actions">
      {!resolved ? <>
        <label>{translate('alert_silence.duration')}
          <select value={duration} onChange={(event) => setDuration(Number(event.target.value))}>
            <option value={900}>{translate('alert_silence.quarter_hour')}</option>
            <option value={3600}>{translate('alert_silence.hour')}</option>
            <option value={86400}>{translate('alert_silence.day')}</option>
          </select>
        </label>
        <button type="button" onClick={() => update(duration)}>{translate('alert_silence.pause')}</button>
      </> : null}
      {active ? <button type="button" onClick={() => update(0)}>{translate('alert_silence.resume')}</button> : null}
    </div>
  </fieldset>
}
