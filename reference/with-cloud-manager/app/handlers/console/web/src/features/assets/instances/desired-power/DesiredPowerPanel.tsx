import { useState } from 'react'
import { requestErrorMessage } from '../../../../shared/api/requests'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { powerLabels, powerObservationSources } from '../../../../shared/display/instance-power'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import { OperationForm } from '../../../operations/forms/OperationForm'
import { maximumAge, powers, readDesiredPower, setDesiredPower, type PowerReport } from './api'
import { assessments, observations } from './labels'

type CorrectionScope = { target: string; account: string; region: string; asset_id: string }
type Props = { target: string; stamp: number; signal: AbortSignal; admin: boolean; correction?: CorrectionScope }

export default function DesiredPowerPanel(props: Props) {
  const [version, setVersion] = useState(0)
  const refresh = () => setVersion((current) => current + 1)
  return <PowerReportRead key={version} {...props} refresh={refresh} />
}

function PowerReportRead({ target, stamp, signal, admin, correction, refresh }: Props & { refresh: () => void }) {
  const [saved, setSaved] = useState<PowerReport>()
  const initial = useResourceRead(target, readDesiredPower, signal)
  if (initial.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (initial.state === 'error') return <p role="alert">{requestErrorMessage(initial.error)}</p>
  const report = saved ?? initial.data
  const { desired, observed } = report
  return <>
    <DetailFields fields={[
      [translate('ui.instance_desired_power'), powerLabels[desired.state]],
      [translate('ui.instance_power_assessment'), assessments[report.assessment]],
      [translate('ui.version_5f76b2bf'), desired.revision],
      [translate('ui.instance_power_modified_at'), timestamp(desired.modified_at)],
      [translate('ui.instance_power_observed'), observed.state ? powerLabels[observed.state] : observations[observed.availability]],
      [translate('ui.instance_power_provider_status'), observed.provider_status],
      [translate('ui.instance_power_observation_source'), powerObservationSources[observed.source]],
      [translate('ui.observation_time'), timestamp(observed.observed_at)],
    ]} />
    <button type="button" onClick={refresh}>{translate('ui.instance_power_refresh')}</button>
    {correction && report.assessment === 'drifted' && <PowerCorrectionForm stamp={stamp} scope={correction} report={report} />}
    {admin ? <DetailForm key={desired.revision} stamp={stamp} submitLabel={translate('ui.instance_power_save')}
      onSubmit={async (form) => {
        const power = powers.safeParse(form.get('state'))
        const age = maximumAge.safeParse(Number(form.get('age')))
        if (!power.success || !age.success) throw new Error(translate('ui.instance_power_invalid_spec'))
        return setDesiredPower(target, report, power.data, age.data, signal)
      }} onSaved={setSaved}>
      <label>{translate('ui.instance_desired_power')}<select name="state" defaultValue={desired.state}>
        {powers.options.map((value) => <option key={value} value={value}>{powerLabels[value]}</option>)}
      </select></label>
      <label>{translate('ui.instance_power_max_age')}<input name="age" type="number" min={60} max={604800}
        defaultValue={desired.max_age_seconds} required /></label>
    </DetailForm> : null}
  </>
}

function PowerCorrectionForm({ stamp, scope, report }: { stamp: number; scope: CorrectionScope; report: PowerReport }) {
  const { target, ...asset } = scope
  return <OperationForm stamp={stamp} target={target} revision={report.ownership_revision}
    submitLabel={translate('ui.request_instance_power_correction')} payload={() => ({
      ...asset,
      desired_revision: report.desired.revision,
      desired_state: report.desired.state,
      observed_at: report.observed.observed_at,
    })}>
    <p>{translate('ui.need_for_independent_approval')}</p>
  </OperationForm>
}
