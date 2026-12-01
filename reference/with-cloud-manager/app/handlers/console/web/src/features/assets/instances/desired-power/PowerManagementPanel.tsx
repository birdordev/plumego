import { useState } from 'react'
import { requestErrorMessage } from '../../../../shared/api/requests'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { translate } from '../../../../shared/i18n/runtime'
import { editableModes, managementCoverages, readPowerManagement, setPowerManagement, type ManagementCoverage, type PowerManagement, type PowerMode } from './management-api'

const modeLabels: Record<PowerMode, string> = {
  account: translate('ui.instance_power_mode_account'),
  observe: translate('ui.instance_power_mode_observe'),
  platform: translate('ui.instance_power_mode_platform'),
  external: translate('ui.instance_power_mode_external'),
}

const coverageLabels: Record<ManagementCoverage, string> = {
  power: translate('ui.instance_management_coverage_power'),
  lifecycle: translate('ui.instance_management_coverage_lifecycle'),
}

export default function PowerManagementPanel({ target, stamp, signal, admin }: {
  target: string; stamp: number; signal: AbortSignal; admin: boolean
}) {
  const [saved, setSaved] = useState<PowerManagement>()
  const initial = useResourceRead(target, readPowerManagement, signal)
  if (initial.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (initial.state === 'error') return <p role="alert">{requestErrorMessage(initial.error)}</p>
  const mode = saved ?? initial.data
  return <>
    <DetailFields fields={[
      [translate('ui.instance_power_management'), modeLabels[mode.mode]],
      [translate('ui.instance_management_coverage'), coverageLabels[mode.coverage]],
      [translate('ui.version_5f76b2bf'), mode.revision],
    ]} />
    <p>{translate('ui.instance_power_management_help')}</p>
    {admin && <DetailForm key={mode.revision} stamp={stamp} submitLabel={translate('ui.instance_management_save')}
      onSaved={setSaved} onSubmit={(form) => {
        const next = editableModes.safeParse(form.get('mode'))
        const coverage = managementCoverages.safeParse(form.get('coverage'))
        if (!next.success || !coverage.success) throw new Error(translate('ui.instance_power_management_invalid'))
        return setPowerManagement(target, mode, { mode: next.data, coverage: coverage.data }, signal)
      }}>
      <label>{translate('ui.instance_power_management')}<select name="mode" defaultValue={mode.mode}>
        {mode.mode === 'account' && <option value="account" disabled>{modeLabels.account}</option>}
        {editableModes.options.map((value) => <option key={value} value={value}>{modeLabels[value]}</option>)}
      </select></label>
      <label>{translate('ui.instance_management_coverage')}<select name="coverage" defaultValue={mode.coverage}>
        {managementCoverages.options.map((value) => <option key={value} value={value}>{coverageLabels[value]}</option>)}
      </select></label>
    </DetailForm>}
  </>
}
