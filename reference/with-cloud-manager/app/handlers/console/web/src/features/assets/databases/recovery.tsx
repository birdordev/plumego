import { translate } from '../../../shared/i18n/runtime'
import type { z } from 'zod'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'
import { placementSchema, recoveryPlacement } from './recovery-placement'
import type { databaseRestoreWindowsSchema } from './schema'

type Snapshot = z.infer<typeof databaseRestoreWindowsSchema>
type Source = { kind: 'time'; snapshot: Snapshot } | { kind: 'backup'; id: string; observedAt: string }
type Placement = NonNullable<ReturnType<typeof recoveryPlacement>>
type Field = Placement['fields'][number]

export function showDatabaseRecovery(asset: Asset, source: Source, placement: Placement) {
  const target = projectURL() + '/databases/recover'
  const schema = placementSchema(placement.fields)
  openDetail(translate('ui.request_to_resume_to_new_instance'), (stamp) => <>
    <p>{asset.name || asset.id} · {asset.account} / {asset.region}</p>
    {source.kind === 'backup' && <dl><dt>{translate('ui.backup_id')}</dt><dd>{source.id}</dd></dl>}
    <p className="hint">{translate('ui.database_recovery_approval_hint', placement.policy)}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_reinstatement')}
      payload={(data) => {
        const name = formText(data, 'name')
        if (!placement.namePattern.test(name) || name === asset.name) {
          throw new Error(translate('ui.enter_a_new_name_of_4_0_characters_start_with_an_english_letter_a', placement.nameMax))
        }
        const selected = schema.safeParse(Object.fromEntries(placement.fields.map((field) => {
          const value = formText(data, field.name)
          return [field.name, field.type === 'number' ? Number(value) : value]
        })))
        if (!selected.success) throw new Error(translate('ui.check_the_placement_parameters_and_sample_specifications'))
        return { account: asset.account, region: asset.region, source_id: asset.id,
          ...restoreSource(source, data, placement.timeStep), engine: placement.engine,
          storage_type: placement.storageType, name, ...selected.data }
      }}>
      <label>{translate('ui.new_instance_name')}<input name="name" required minLength={4} maxLength={placement.nameMax} /></label>
      {source.kind === 'time' && <label>{translate('ui.recovery_time_utc')}<input name="time" type="datetime-local" required step={placement.timeStep} /></label>}
      {placement.fields.map((field) => <PlacementInput key={field.name} field={field} />)}
    </OperationForm>
  </>)
}

function restoreSource(source: Source, data: FormData, timeStep: Placement['timeStep']) {
  if (source.kind === 'backup') return { observed_at: source.observedAt, backup_id: source.id }
  const time = Date.parse(formText(data, 'time') + 'Z')
  if (timeStep === '1' && Number.isFinite(time) && time % 1000 !== 0) {
    throw new Error(translate('ui.the_return_time_of_the_cloud_manufacturer_must_be_precise_to_the'))
  }
  if (!source.snapshot.windows.some((window) => time >= Date.parse(window.start_at) && time <= Date.parse(window.end_at))) {
    throw new Error(translate('ui.the_recovery_period_must_be_within_the_recoverable_period_provide'))
  }
  return { observed_at: source.snapshot.observed_at, restore_time: new Date(time).toISOString() }
}

function PlacementInput({ field }: { field: Field }) {
  return <label>{field.label}
    {field.type === 'select' ? <select name={field.name} required>
      <option value="">{translate('ui.please_choose')}</option>
      {field.options.map((option) => <option key={option}>{option}</option>)}
    </select> : field.type === 'number'
      ? <input name={field.name} type="number" required min={field.min} max={field.max} step={field.step} />
      : <input name={field.name} required maxLength={128} />}
  </label>
}
