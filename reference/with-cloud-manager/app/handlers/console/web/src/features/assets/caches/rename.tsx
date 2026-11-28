import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const nameSchema = z.string().regex(/^[A-Za-z][A-Za-z0-9_-]{3,59}$/)

export function showCacheRename(asset: Asset) {
  const target = projectURL() + '/caches/rename'
  openDetail(translate('ui.request_cache_instances_change_name'), (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p>{(translate('ui.current_name') + ' ')}{asset.name || translate('ui.unnamed')}{(' ' + translate('ui.need_for_independent_approval'))}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_a_change_of_name')}
      payload={(data) => {
        const name = formText(data, 'name')
        if (!nameSchema.safeParse(name).success) throw new Error(translate('ui.enter_a_name_of_4_60_characters_start_with_an_english_letter_lett'))
        if (name === asset.name) throw new Error(translate('ui.please_fill_in_a_new_name_that_differs_from_the_current_name'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, current_name: asset.name, name }
      }}>
      <label>{translate('ui.new_name')}<input name="name" required minLength={4} maxLength={60} /></label>
      <p className="hint">{translate('ui.starts_with_the_letter_and_may_contain_letters_numbers_underlined')}</p>
    </OperationForm>
  </>)
}
