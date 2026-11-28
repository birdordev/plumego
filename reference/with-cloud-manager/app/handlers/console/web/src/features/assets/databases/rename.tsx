import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const namePattern = '[A-Za-z\\p{Script=Han}][A-Za-z0-9_\\p{Script=Han}]{3,58}'
const nameSchema = z.string().regex(new RegExp('^(?:' + namePattern + ')$', 'u'))
  .refine((name) => new TextEncoder().encode(name).length <= 64)

export function showDatabaseRename(asset: Asset) {
  const target = projectURL() + '/databases/rename'
  openDetail(translate('ui.request_for_an_instance_of_a_database_change_of_name'), (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p>{(translate('ui.current_name') + ' ')}{asset.name || translate('ui.unnamed')}{(' ' + translate('ui.need_for_independent_approval'))}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_a_change_of_name')}
      payload={(data) => {
        const name = formText(data, 'name')
        if (!nameSchema.safeParse(name).success) throw new Error(translate('ui.the_name_shall_be_4_59_characters_and_not_exceed_64_bytes'))
        if (name === asset.name) throw new Error(translate('ui.please_fill_in_a_new_name_that_differs_from_the_current_name'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, current_name: asset.name, name }
      }}>
      <label>{translate('ui.new_name')}<input name="name" required pattern={namePattern} /></label>
      <p className="hint">{translate('ui.start_with_an_english_letter_or_a_chinese_character_you_may_inclu')}</p>
    </OperationForm>
  </>)
}
