import { translate } from '../../../shared/i18n/runtime'
import { batchInputSchema } from './schema'

export function batchInputError(payload: string) {
  let data: unknown
  try {
    data = JSON.parse(payload)
  } catch {
    return translate('ui.please_fill_in_a_valid_json')
  }
  if (!batchInputSchema.safeParse(data).success) {
    return translate('ui.enter_1_25_operations_and_provide_the_asset_account_region_and_ow')
  }
  return ''
}
