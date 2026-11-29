import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { kinds } from '../../assets/labels'
import { tagKinds } from './schema'

export type RuleDraft = { id: string; kind: string; keys: string }

type Props = {
  draft: RuleDraft
  index: number
  disabled: boolean
  onChange: (draft: RuleDraft) => void
  onRemove: () => void
}

export function TagPolicyRuleFields({ draft, index, disabled, onChange, onRemove }: Props) {
  return <fieldset disabled={disabled}>
    <legend>{translate('ui.governance_rule_number', formatNumber(index + 1))}</legend>
    <label>{translate('ui.resource_type')}<select value={draft.kind} onChange={(event) => onChange({ ...draft, kind: event.target.value })}>
        {tagKinds.options.map((kind) => <option value={kind} key={kind}>{kinds[kind] ?? kind}</option>)}
      </select>
    </label>
    <label>{translate('ui.always_fill_in_tag_keys_one_for_each_row')}<textarea value={draft.keys} rows={3} required onChange={(event) => onChange({ ...draft, keys: event.target.value })} />
    </label>
    <button type="button" onClick={onRemove}>{translate('ui.remove_rules')}</button>
  </fieldset>
}
